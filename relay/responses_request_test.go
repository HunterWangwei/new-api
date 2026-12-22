package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestPrepareResponsesRequestDeepSeekEffectiveReasoning(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	previous := settings.PassThroughRequestEnabled
	t.Cleanup(func() { settings.PassThroughRequestEnabled = previous })
	settings.PassThroughRequestEnabled = false
	const input = `[{"type":"function_call","call_id":"c1","name":"lookup","arguments":"{}"}]`
	for _, tc := range []struct {
		name, effort, override, endpoint         string
		passthrough, replaceInput, wantReasoning bool
		globalPassthrough                        bool
	}{
		{name: "override enables thinking", effort: "none", override: "high", wantReasoning: true},
		{name: "override disables thinking", effort: "high", override: "none"},
		{name: "override replaces history", effort: "high", override: "high", replaceInput: true, wantReasoning: true},
		{name: "no override", effort: "high", wantReasoning: true},
		{name: "thinking disabled", effort: "none"},
		{name: "third party endpoint", effort: "none", override: "high", endpoint: "https://other.example"},
		{name: "passthrough bypasses overrides and normalization", effort: "none", override: "high", passthrough: true},
		{name: "global passthrough bypasses normalization", effort: "high", globalPassthrough: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings.PassThroughRequestEnabled = tc.globalPassthrough
			endpoint := tc.endpoint
			if endpoint == "" {
				endpoint = "https://API.DEEPSEEK.COM:443/v1"
			}
			raw := `{"model":"deepseek-flash","reasoning":{"effort":"` + tc.effort + `"},"input":` + input + `}`
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "deepseek-flash")
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeDeepSeek)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, endpoint)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: tc.passthrough})
			if tc.override != "" {
				ops := []any{map[string]any{"path": "reasoning.effort", "mode": "set", "value": tc.override}, map[string]any{"path": "vendor_extension", "mode": "set", "value": "preserved"}}
				if tc.replaceInput {
					var replacement any
					require.NoError(t, common.Unmarshal([]byte(input), &replacement))
					ops = append(ops, map[string]any{"path": "input", "mode": "set", "value": replacement})
				}
				common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"operations": ops})
			}
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.Unmarshal([]byte(raw), &req))
			info := relaycommon.GenRelayInfoResponses(c, &req)
			_, body, closer, apiErr := PrepareResponsesRequest(c, info, &req)
			require.Nil(t, apiErr)
			t.Cleanup(func() { require.NoError(t, closer.Close()) })
			wire, err := io.ReadAll(body)
			require.NoError(t, err)
			if tc.passthrough || tc.globalPassthrough {
				assert.JSONEq(t, raw, string(wire))
				return
			}
			wantEffort := tc.effort
			if tc.override != "" {
				wantEffort = tc.override
				assert.Equal(t, "preserved", gjson.GetBytes(wire, "vendor_extension").String())
			}
			assert.Equal(t, wantEffort, gjson.GetBytes(wire, "reasoning.effort").String())
			if tc.wantReasoning {
				assert.Equal(t, "reasoning", gjson.GetBytes(wire, "input.0.type").String())
				assert.Equal(t, " ", gjson.GetBytes(wire, "input.0.content.0.text").String())
				assert.Equal(t, "function_call", gjson.GetBytes(wire, "input.1.type").String())
			} else {
				assert.JSONEq(t, input, gjson.GetBytes(wire, "input").Raw)
			}
		})
	}
}

// finalizedEgressPlugin rejects a body whose first input item is reasoning,
// which only the DeepSeek finalizer adds to the test request.
const finalizedEgressPlugin = `export const meta = {apiVersion: 1, key: "rp-finalized-egress", name: "Finalized egress", version: "1.0.0", author: {name: "Test"}};
export function egress(ctx, req) {
  const input = req.body && req.body.input;
  if (Array.isArray(input) && input.length && input[0].type === "reasoning") {
    return {action: "reject", code: "finalized.seen", message: "Egress saw the finalized body"};
  }
  return {action: "continue"};
}`

func TestPrepareResponsesRequestEgressReadsTheFinalizedBody(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	previous := settings.PassThroughRequestEnabled
	t.Cleanup(func() { settings.PassThroughRequestEnabled = previous })
	settings.PassThroughRequestEnabled = false
	require.NoError(t, i18n.Init())
	plugin, err := jsplugin.DefaultRegistry.Register(finalizedEgressPlugin, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key) })
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: `[{"id":"fe","name":"Finalized","plugin":"rp-finalized-egress","enabled":true,"global":true}]`}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: "[]"}))
	})

	raw := `{"model":"deepseek-flash","reasoning":{"effort":"high"},"input":[{"type":"function_call","call_id":"c1","name":"lookup","arguments":"{}"}]}`
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "deepseek-flash")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeDeepSeek)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://api.deepseek.com")
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{})
	_, _, apiErr := requestplugin.Ingress(c, types.RelayFormatOpenAIResponses)
	require.Nil(t, apiErr)
	var req dto.OpenAIResponsesRequest
	require.NoError(t, common.Unmarshal([]byte(raw), &req))
	info := relaycommon.GenRelayInfoResponses(c, &req)
	_, _, closer, apiErr := PrepareResponsesRequest(c, info, &req)
	if closer != nil {
		t.Cleanup(func() { _ = closer.Close() })
	}
	require.NotNil(t, apiErr, "egress must read the reasoning item the finalizer added")
	assert.Equal(t, types.ErrorCodeRequestRejected, apiErr.GetErrorCode())
}

type searchRoundTrip func(*http.Request) (*http.Response, error)

func (f searchRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWebSearchRelay(t *testing.T) {
	oldOptions, oldTransport := common.OptionMap, http.DefaultTransport
	t.Cleanup(func() { common.OptionMap = oldOptions; http.DefaultTransport = oldTransport })
	common.OptionMap = map[string]string{"WebSearchTavilyKey": "first", "WebSearchBochaKey": "second", "WebSearchBraveKey": "third"}
	var calls []string
	http.DefaultTransport = searchRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.Hostname())
		b, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.NotContains(t, string(b), "private")
		status, body := 200, ""
		switch r.URL.Hostname() {
		case "api.tavily.com":
			assert.Equal(t, "Bearer first", r.Header.Get("Authorization"))
			status = 429
		case "api.bochaai.com":
			assert.Equal(t, "Bearer second", r.Header.Get("Authorization"))
			assert.Equal(t, "news", gjson.GetBytes(b, "query").String())
			body = `{"data":{"webPages":{"value":[{"url":"https://example.org/bocha","summary":"news today"}]}}}`
		case "api.search.brave.com":
			assert.Equal(t, "third", r.Header.Get("X-Subscription-Token"))
			assert.Empty(t, r.Header.Get("Authorization"))
			assert.Equal(t, "news", gjson.GetBytes(b, "q").String())
			body = `{"web":{"results":[{"url":"https://example.org/brave","description":"verified"}]}}`
		default:
			t.Fatal("unexpected host")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	raw := []byte(`{"stream":true,"messages":[{"role":"system","content":"private"},{"role":"user","content":"news"}],"tools":[{"type":"deepseek_web_search"},{"type":"function","function":{"name":"keep"}}]}`)
	out, apiErr := applyWebSearch(c, raw)
	require.Nil(t, apiErr)
	assert.Equal(t, raw, out)
	common.OptionMap["WebSearchProviders"] = "tavily,bocha,brave"
	for range 2 {
		out, apiErr = applyWebSearch(c, raw)
		require.Nil(t, apiErr)
		assert.True(t, gjson.GetBytes(out, "stream").Bool())
		assert.Contains(t, gjson.GetBytes(out, "messages.1.content").String(), "https://example.org/bocha")
		assert.JSONEq(t, `[{"type":"function","function":{"name":"keep"}}]`, gjson.GetBytes(out, "tools").Raw)
	}
	assert.Equal(t, []string{"api.tavily.com", "api.bochaai.com"}, calls)
	out, apiErr = applyWebSearch(c, []byte(`{"input":"skip","tools":[{"type":"web_search"}],"tool_choice":"none"}`))
	require.Nil(t, apiErr)
	assert.JSONEq(t, `{"input":"skip"}`, string(out))
	out, apiErr = applyWebSearch(c, []byte(`{"input":"private","tools":[{"type":"web_search","external_web_access":false}]}`))
	require.Nil(t, apiErr)
	assert.JSONEq(t, `{"input":"private"}`, string(out))
	assert.Len(t, calls, 2)
	chat := []byte(`{"model":"deepseek-flash","stream":true,"messages":[{"role":"user","content":"news"}]}`)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "deepseek-flash")
	out, apiErr = applyWebSearch(c, chat)
	require.Nil(t, apiErr)
	assert.Equal(t, chat, out)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "deepseek-flash-search")
	out, apiErr = applyWebSearch(c, chat)
	require.Nil(t, apiErr)
	assert.Equal(t, chat, out)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "deepseek-flash-online")
	out, apiErr = applyWebSearch(c, chat)
	require.Nil(t, apiErr)
	assert.Contains(t, gjson.GetBytes(out, "messages.0.content").String(), "https://example.org/bocha")
	assert.Equal(t, "deepseek-flash", gjson.GetBytes(out, "model").String())
	assert.False(t, gjson.GetBytes(out, "tools").Exists())
	c, _ = gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/pg/chat/completions", nil)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "deepseek-flash-online")
	out, apiErr = applyWebSearch(c, chat)
	require.Nil(t, apiErr)
	assert.Contains(t, gjson.GetBytes(out, "messages.0.content").String(), "https://example.org/bocha")
	assert.True(t, gjson.GetBytes(out, "stream").Bool())
	assert.Equal(t, []string{"api.tavily.com", "api.bochaai.com"}, calls[2:])
	common.OptionMap["WebSearchProviders"] = "brave"
	c, _ = gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "deepseek-flash")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeDeepSeek)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://other.example")
	common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"operations": []any{map[string]any{"path": "tools", "mode": "set", "value": []any{map[string]any{"type": "web_search"}}}}})
	var req dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr(`{"model":"deepseek-flash","input":[{"role":"user","content":[{"type":"input_text","text":"news"}]}],"stream":true}`, &req))
	_, reader, closer, apiErr := PrepareResponsesRequest(c, relaycommon.GenRelayInfoResponses(c, &req), &req)
	require.Nil(t, apiErr)
	defer closer.Close()
	wire, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Contains(t, string(wire), "https://example.org/brave")
	assert.False(t, gjson.GetBytes(wire, "tools").Exists())
	assert.True(t, gjson.GetBytes(wire, "stream").Bool())
	common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{})
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "deepseek-flash-online")
	c.Set("model_mapping", `{"deepseek-flash-online":"deepseek-flash"}`)
	require.NoError(t, common.UnmarshalJsonStr(`{"model":"deepseek-flash-online","input":"news","stream":true}`, &req))
	_, reader, closer, apiErr = PrepareResponsesRequest(c, relaycommon.GenRelayInfoResponses(c, &req), &req)
	require.Nil(t, apiErr)
	defer closer.Close()
	wire, err = io.ReadAll(reader)
	require.NoError(t, err)
	assert.Contains(t, gjson.GetBytes(wire, "input").String(), "https://example.org/brave")
	assert.Equal(t, "deepseek-flash", gjson.GetBytes(wire, "model").String())
	assert.True(t, gjson.GetBytes(wire, "stream").Bool())
	assert.False(t, gjson.GetBytes(wire, "tools").Exists())
	common.OptionMap["WebSearchProviders"] = "tavily"
	_, apiErr = applyWebSearch(c, []byte(`{"input":"other","tools":[{"type":"web_search"}]}`))
	require.NotNil(t, apiErr)
	assert.Equal(t, 502, apiErr.StatusCode)
}

func TestSearchRelevance(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, beijingZone)
	intent := parseSearchIntent("搜索 PostgreSQL 官方网站。请仅返回本轮附带的搜索完成时间、首条搜索结果的原始标题和完整URL。")
	assert.Equal(t, "PostgreSQL official website", intent.query)
	results := intent.rank([]searchHit{
		{Title: "搜索接口", URL: "https://unrelated.example/", score: 1},
		{Title: "PostgreSQL 官网介绍", URL: "https://postgresql.example.org/", score: 0.9},
		{Title: "PostgreSQL", URL: "https://www.postgresql.org/", score: 0.6},
		{Title: "PostgreSQL", URL: "https://www.postgresql.org/?utm_source=x#link"},
	}, now)
	require.Len(t, results, 2)
	assert.Equal(t, "https://www.postgresql.org/", results[0].URL)
	docs := parseSearchIntent("搜索 Go 编程语言官方网站 site:example.org")
	filtered := docs.rank([]searchHit{
		{Title: "Go", URL: "https://example.org.fake.com/"},
		{Title: "Go", URL: "https://docs.example.org/"},
	}, now)
	require.Len(t, filtered, 1)
	assert.Equal(t, "https://docs.example.org/", filtered[0].URL)
	news := parseSearchIntent("今天广西玉林有什么新闻？请附上来源链接")
	assert.Equal(t, "今天广西玉林 新闻", news.query)
	results = news.rank([]searchHit{
		{Title: "广西玉林旧闻", URL: "https://example.org/old", published: now.AddDate(-2, 0, 0)},
		{Title: "玉林无日期", URL: "https://example.org/unknown"},
		{Title: "无关新闻", URL: "https://example.org/unrelated", published: now},
		{Title: "广西玉林报道", URL: "https://example.org/new", published: searchPublication(gjson.Parse(`{"published_date":"Mon, 21 Dec 2026 16:01:00 GMT"}`))},
	}, now)
	require.Len(t, results, 1)
	assert.Equal(t, "2026-12-22", results[0].Date)
	assert.Equal(t, "https://example.org/new", results[0].URL)
}

func TestTavilyRoundRobin(t *testing.T) {
	t.Setenv("TAVILY_COUNT_DIR", t.TempDir())
	provider := searchProvider{"tavily", "first, second\r\nfirst"}
	var calls []string
	client := &http.Client{Transport: searchRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.Header.Get("Authorization"))
		status := http.StatusOK
		body := `{"results":[{"url":"https://example.org","content":"hit"}]}`
		data, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch gjson.GetBytes(data, "query").String() {
		case "limited":
			if len(calls) == 4 {
				status = http.StatusTooManyRequests
			}
		case "empty":
			body = `{"results":[]}`
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	for range 3 {
		require.Len(t, provider.search(t.Context(), client, "normal"), 1)
	}
	require.Len(t, calls, 3)
	assert.ElementsMatch(t, []string{"Bearer first", "Bearer second"}, calls[:2])
	assert.Equal(t, calls[0], calls[2])
	require.Len(t, provider.search(t.Context(), client, "limited"), 1)
	require.Len(t, calls, 5)
	assert.NotEqual(t, calls[3], calls[4])
	assert.Empty(t, provider.search(t.Context(), client, "empty"))
	assert.Len(t, calls, 6)
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = searchRoundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 401, Body: http.NoBody}, nil
	})
	keys := []string{strings.TrimPrefix(calls[1], "Bearer "), strings.TrimPrefix(calls[0], "Bearer ")}
	for range 2 {
		rows := service.GetTavilyUsage(t.Context(), keys)
		require.NotNil(t, rows[0].LocalCalls)
		require.NotNil(t, rows[1].LocalCalls)
		assert.Equal(t, uint64(1), *rows[0].LocalCalls)
		assert.Equal(t, uint64(3), *rows[1].LocalCalls)
	}
}
