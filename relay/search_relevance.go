package relay

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"golang.org/x/net/publicsuffix"
)

var (
	searchPrefix       = regexp.MustCompile(`(?i)^(?:(?:请|帮我|麻烦|联网|上网|在线|帮忙|给我|一下|搜索|搜一下|搜一搜|查找|查询|查一下|检索|使用联网搜索|please\b|search(?: the web)? for\b|look up\b)[\s:：，,]*)+`)
	searchInstructions = regexp.MustCompile(`(?i)[。！？；，,;!?\n]+\s*(?:请|只需|仅需|只要|只返回|只输出|返回|附上|给出|并附|要求|回答|限\d|用一句话|provide\b|give\b|return\b|only\b|please\b|include\b|answer\b)`)
	searchWords        = regexp.MustCompile(`[a-z0-9]+|[\p{Han}]+`)
	regexpLatin        = regexp.MustCompile(`[a-zA-Z]`)
	searchSite         = regexp.MustCompile(`(?i)(?:^|\s)site:([a-z0-9-]+(?:\.[a-z0-9-]+)+)(?:\s|$)`)
	goLanguage         = regexp.MustCompile(`(?i)\b(?:golang|go\s*(?:编程语言|语言|programming language))`)
	searchOfficial     = regexp.MustCompile(`(?i)官方网站|官网|官方文档|官方主页|\bofficial\b`)
	searchNews         = regexp.MustCompile(`(?i)新闻|快讯|资讯|头条|消息|时事|\bnews\b`)
	searchToday        = regexp.MustCompile(`(?i)今天|今日|\btoday\b`)
	searchRecent       = regexp.MustCompile(`(?i)最新|近期|最近|实时|\b(latest|recent|current)\b`)
	searchLive         = regexp.MustCompile(`(?i)天气|气温|股价|汇率|实时价格|\b(weather|forecast|exchange rate|stock price)\b`)
	beijingZone        = time.FixedZone("UTC+8", 8*60*60)
)

type searchIntent struct {
	query                               string
	domain                              string
	terms                               []string
	official, news, today, recent, live bool
}

func parseSearchIntent(raw string) searchIntent {
	q := strings.TrimSpace(raw)
	if _, subject, ok := strings.Cut(q, "搜索主题："); ok && strings.TrimSpace(subject) != "" {
		q = subject
	}
	if loc := searchInstructions.FindStringIndex(q); loc != nil && loc[0] > 0 {
		q = q[:loc[0]]
	}
	q = strings.Trim(searchPrefix.ReplaceAllString(q, ""), " \n\t。？！?!")
	if q == "" {
		q = raw
	}
	in := searchIntent{
		query: q, official: searchOfficial.MatchString(q),
		news: searchNews.MatchString(q), today: searchToday.MatchString(q),
		recent: searchRecent.MatchString(q), live: searchLive.MatchString(q),
	}
	// Respect explicit site restrictions before resolving ambiguous official names.
	if match := searchSite.FindStringSubmatch(q); match != nil {
		in.domain = strings.ToLower(match[1])
	} else if in.official && goLanguage.MatchString(q) {
		in.domain = "go.dev"
	}
	if in.official && regexpLatin.MatchString(q) {
		in.query = strings.NewReplacer("官方网站", " official website", "官网", " official website", "官方文档", " official documentation", "编程语言", " programming language").Replace(q)
	}
	if in.news {
		in.query = strings.NewReplacer("有什么", " ", "有哪些", " ").Replace(in.query)
	}
	in.query = strings.Join(strings.Fields(in.query), " ")
	topic := strings.ToLower(searchSite.ReplaceAllString(in.query, " "))
	for _, noise := range []*regexp.Regexp{searchOfficial, searchNews, searchToday, searchRecent} {
		topic = noise.ReplaceAllString(topic, " ")
	}
	for _, word := range searchWords.FindAllString(topic, -1) {
		switch word {
		case "the", "and", "for", "of", "in", "website", "homepage", "documentation", "docs", "programming", "language", "api", "site", "有哪些", "有什么", "什么", "怎么", "如何", "哪些", "一个":
			continue
		}
		if regexpLatin.MatchString(word) {
			if len(word) >= 2 {
				in.terms = append(in.terms, word)
			}
			continue
		}
		runes := []rune(word)
		for i := 1; i < len(runes); i++ {
			in.terms = append(in.terms, string(runes[i-1:i+1]))
		}
	}
	return in
}

func searchPublication(item gjson.Result) time.Time {
	for _, field := range []string{"published_date", "datePublished", "page_age", "article.published_time"} {
		raw := item.Get(field).String()
		if raw == "" {
			continue
		}
		if t, err := http.ParseTime(raw); err == nil {
			return t
		}
		for _, layout := range []string{time.RFC3339, time.RFC1123Z, time.DateOnly, "2006-01-02T15:04:05"} {
			if t, err := time.ParseInLocation(layout, raw, beijingZone); err == nil {
				return t
			}
		}
	}
	return time.Time{}
}

func (in searchIntent) rank(hits []searchHit, now time.Time) []searchHit {
	now = now.In(beijingZone)
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, beijingZone)
	ranked := hits[:0]
	for _, h := range hits {
		u, _ := url.Parse(h.URL)
		host := strings.ToLower(u.Hostname())
		if in.domain != "" && host != in.domain && !strings.HasSuffix(host, "."+in.domain) {
			continue
		}
		domain, _ := publicsuffix.EffectiveTLDPlusOne(host)
		brand, _, _ := strings.Cut(domain, ".")
		heading, body := strings.ToLower(h.Title), strings.ToLower(h.Snippet)
		if in.news && in.today && (h.published.Before(midnight) || h.published.After(now)) {
			continue
		}
		if in.news && in.recent && !h.published.IsZero() && h.published.Before(now.AddDate(0, 0, -7)) {
			continue
		}
		if !h.published.IsZero() {
			h.Date = h.published.In(beijingZone).Format(time.DateOnly)
			if in.news || in.recent {
				age := now.Sub(h.published).Hours()
				if age < 0 {
					continue
				}
				h.score += 2 / (1 + age/24)
			}
		}
		matched := 0
		for _, term := range in.terms {
			switch {
			case brand == term:
				h.score += 2
				if in.official {
					h.score += 6
				}
			case strings.Contains(heading, term):
				h.score += 1.5
			case strings.Contains(body, term):
				h.score += 0.5
			default:
				continue
			}
			matched++
		}
		if matched == 0 && len(in.terms) > 0 && (in.official || in.news || len(in.terms) > 1) && in.domain == "" {
			continue
		}
		if in.official && (u.Path == "" || u.Path == "/") && len(in.terms) == 1 && brand == in.terms[0] && !strings.Contains(in.query, "documentation") {
			h.score++
		}
		ranked = append(ranked, h)
	}
	slices.SortStableFunc(ranked, func(a, b searchHit) int {
		if a.score > b.score {
			return -1
		}
		if a.score < b.score {
			return 1
		}
		return 0
	})
	seen := map[string]bool{}
	result := ranked[:0]
	for _, h := range ranked {
		u, _ := url.Parse(h.URL)
		u.Fragment = ""
		query := u.Query()
		for k := range query {
			if strings.HasPrefix(k, "utm_") || k == "fbclid" || k == "gclid" {
				query.Del(k)
			}
		}
		u.RawQuery = query.Encode()
		key := strings.TrimSuffix(u.String(), "/")
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, h)
		if len(result) == 5 {
			break
		}
	}
	return result
}
