package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
)

func TavilyKeys(raw string) []string {
	seen := map[string]bool{}
	var keys []string
	for key := range strings.FieldsFuncSeq(raw, func(r rune) bool { return unicode.IsSpace(r) || r == ',' || r == '，' }) {
		if !seen[key] {
			keys = append(keys, key)
			seen[key] = true
		}
	}
	return keys
}

type TavilyUsage struct {
	Index         int     `json:"index"`
	LocalCalls    *uint64 `json:"local_calls"`
	Used          *int64  `json:"used"`
	Remaining     *int64  `json:"remaining"`
	PlanUsed      *int64  `json:"plan_used"`
	PlanLimit     *int64  `json:"plan_limit"`
	PlanRemaining *int64  `json:"plan_remaining"`
}

// Each gateway keeps its own counters. Key order and account limits can change.
var tavilyCountMu sync.Mutex

func tavilyCountPath(key string) string {
	dir := common.GetEnvOrDefaultString("TAVILY_COUNT_DIR", "tavily-counts")
	return filepath.Join(dir, fmt.Sprintf("%x.count", sha256.Sum256([]byte(key))))
}

func readTavilyCount(path string) (uint64, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
}

func RecordTavilySuccess(key string) error {
	tavilyCountMu.Lock()
	defer tavilyCountMu.Unlock()
	path := tavilyCountPath(key)
	count, err := readTavilyCount(path)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".count-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(strconv.FormatUint(count+1, 10))
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

// Account credits can be shared by several keys. Never aggregate them.
func GetTavilyUsage(ctx context.Context, keys []string) []TavilyUsage {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	rows := make([]TavilyUsage, len(keys))
	var wg sync.WaitGroup
	workers := make(chan struct{}, 4)
	for i, key := range keys {
		rows[i].Index = i + 1
		tavilyCountMu.Lock()
		count, err := readTavilyCount(tavilyCountPath(key))
		tavilyCountMu.Unlock()
		if err == nil {
			rows[i].LocalCalls = &count
		}
		workers <- struct{}{}
		wg.Go(func() {
			defer func() { <-workers }()
			if ctx.Err() != nil {
				return
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.tavily.com/usage", nil)
			if err != nil {
				return
			}
			req.Header.Set("Authorization", "Bearer "+key)
			req.Header.Set("Cache-Control", "no-cache")
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return
			}
			var data struct {
				Key     struct{ Usage, Limit *int64 } `json:"key"`
				Account struct {
					Usage *int64 `json:"plan_usage"`
					Limit *int64 `json:"plan_limit"`
				} `json:"account"`
			}
			if common.DecodeJson(io.LimitReader(resp.Body, 64<<10), &data) != nil || data.Key.Usage == nil {
				return
			}
			rows[i].Used = data.Key.Usage
			rows[i].PlanUsed = data.Account.Usage
			rows[i].PlanLimit = data.Account.Limit
			if data.Key.Limit != nil {
				remaining := max(0, *data.Key.Limit-*data.Key.Usage)
				rows[i].Remaining = &remaining
			}
			if data.Account.Limit != nil && data.Account.Usage != nil {
				remaining := max(0, *data.Account.Limit-*data.Account.Usage)
				rows[i].PlanRemaining = &remaining
			}
		})
	}
	wg.Wait()
	return rows
}
