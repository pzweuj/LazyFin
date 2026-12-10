package fx

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	"lazyfin/internal/review"
)

// FetchedRate represents one live exchange rate converting FromCurrency -> ToCurrency.
type FetchedRate struct {
	FromCurrency string `json:"from_currency"`
	ToCurrency   string `json:"to_currency"`
	RateMicro    int64  `json:"rate_micro"`
	RateDate     string `json:"rate_date"`
	Source       string `json:"source"`
}

// Fetcher pulls free public live exchange rates (Frankfurter/ECB primary, open.er-api.com fallback).
type Fetcher struct {
	httpClient      *http.Client
	frankfurterBase string
	erAPIBase       string
}

// NewFetcher constructs a live FX fetcher with sensible timeouts.
func NewFetcher() *Fetcher {
	return &Fetcher{
		httpClient:      &http.Client{Timeout: 12 * time.Second},
		frankfurterBase: "https://api.frankfurter.dev/v1",
		erAPIBase:       "https://open.er-api.com/v6",
	}
}

// ecbSupportedCurrencies is the set of ISO currencies published by ECB/Frankfurter.
// Filtering unsupported symbols (like TWD) before querying Frankfurter prevents a 404 from failing supported pairs.
var ecbSupportedCurrencies = map[string]bool{
	"AUD": true, "BGN": true, "BRL": true, "CAD": true, "CHF": true, "CNY": true,
	"CZK": true, "DKK": true, "EUR": true, "GBP": true, "HKD": true, "HUF": true,
	"IDR": true, "ILS": true, "INR": true, "ISK": true, "JPY": true, "KRW": true,
	"MXN": true, "MYR": true, "NOK": true, "NZD": true, "PHP": true, "PLN": true,
	"RON": true, "SEK": true, "SGD": true, "THB": true, "TRY": true, "USD": true,
	"ZAR": true,
}

// FetchLatestRates fetches live exchange rates converting each currency in fromCurrencies into toCurrency.
func (f *Fetcher) FetchLatestRates(ctx context.Context, toCurrency string, fromCurrencies []string) (map[string]FetchedRate, []string, error) {
	return f.FetchRatesForDate(ctx, "", toCurrency, fromCurrencies)
}

// FetchRatesForYear fetches year-end historical rates (YYYY-12-31) for past years,
// or latest rates for the current/future year.
func (f *Fetcher) FetchRatesForYear(ctx context.Context, year int, toCurrency string, fromCurrencies []string) (map[string]FetchedRate, []string, error) {
	nowYear := time.Now().Year()
	if year > 0 && year < nowYear {
		return f.FetchRatesForDate(ctx, fmt.Sprintf("%d-12-31", year), toCurrency, fromCurrencies)
	}
	return f.FetchRatesForDate(ctx, "", toCurrency, fromCurrencies)
}

func isValidCurrencyCode(code string) bool {
	if len(code) < 3 || len(code) > 5 {
		return false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < 'A' || code[i] > 'Z' {
			return false
		}
	}
	return true
}

// FetchRatesForDate fetches exchange rates for a specific historical date (YYYY-MM-DD) or latest if date is empty.
func (f *Fetcher) FetchRatesForDate(ctx context.Context, date string, toCurrency string, fromCurrencies []string) (map[string]FetchedRate, []string, error) {
	to := review.NormalizeCurrency(toCurrency)
	if !isValidCurrencyCode(to) {
		return nil, nil, fmt.Errorf("无效的目标币种代码: %q", toCurrency)
	}
	date = strings.TrimSpace(date)
	isHistorical := date != ""
	if isHistorical {
		parsed, err := time.Parse("2006-01-02", date)
		if err != nil || parsed.Format("2006-01-02") != date {
			return nil, nil, fmt.Errorf("无效的汇率日期格式（需为 YYYY-MM-DD）: %q", date)
		}
	}

	want := make([]string, 0, len(fromCurrencies))
	seen := map[string]bool{to: true}
	for _, c := range fromCurrencies {
		nc := review.NormalizeCurrency(c)
		if isValidCurrencyCode(nc) && !seen[nc] {
			seen[nc] = true
			want = append(want, nc)
		}
	}
	if len(want) == 0 {
		return map[string]FetchedRate{}, nil, nil
	}

	results := make(map[string]FetchedRate, len(want))

	// 1. Primary source: Frankfurter (European Central Bank daily reference rates, supports historical dates!)
	var firstErr error
	if ecbSupportedCurrencies[to] {
		var ecbTargets []string
		for _, fc := range want {
			if ecbSupportedCurrencies[fc] {
				ecbTargets = append(ecbTargets, fc)
			}
		}
		if len(ecbTargets) > 0 {
			sourceLabel := "实时汇率 (Frankfurter/ECB)"
			if isHistorical {
				sourceLabel = "历史收盘汇率 (Frankfurter/ECB)"
			}
			if frankRates, frankDate, err := f.fetchFrankfurter(ctx, date, to, ecbTargets); err == nil {
				for _, fc := range ecbTargets {
					if raw, ok := frankRates[fc]; ok {
						if rm, err := reciprocalToMicro(raw); err == nil {
							results[fc] = FetchedRate{
								FromCurrency: fc,
								ToCurrency:   to,
								RateMicro:    rm,
								RateDate:     frankDate,
								Source:       sourceLabel,
							}
						}
					}
				}
			} else {
				firstErr = err
			}
		}
	}

	// 2. Fallback / supplement for latest rates (or non-ECB currencies like TWD): open.er-api.com.
	// Note: open.er-api only serves latest rates, so for historical dates we do NOT silently substitute today's rate.
	var missing []string
	for _, fc := range want {
		if _, ok := results[fc]; !ok {
			missing = append(missing, fc)
		}
	}
	if len(missing) > 0 && !isHistorical {
		if erRates, erDate, err := f.fetchOpenERAPI(ctx, to); err == nil {
			for _, fc := range missing {
				if raw, ok := erRates[fc]; ok {
					if rm, err := reciprocalToMicro(raw); err == nil {
						results[fc] = FetchedRate{
							FromCurrency: fc,
							ToCurrency:   to,
							RateMicro:    rm,
							RateDate:     erDate,
							Source:       "实时汇率 (open.er-api)",
						}
					}
				}
			}
		} else if len(results) == 0 {
			if firstErr != nil {
				return nil, want, fmt.Errorf("公共汇率接口暂不可达（Frankfurter: %v；ER-API: %v）", firstErr, err)
			}
			return nil, want, fmt.Errorf("公共汇率接口暂不可达: %v", err)
		}
	} else if len(results) == 0 && firstErr != nil {
		return nil, want, fmt.Errorf("历史汇率接口暂不可达（Frankfurter: %v）", firstErr)
	}

	var stillMissing []string
	for _, fc := range want {
		if _, ok := results[fc]; !ok {
			stillMissing = append(stillMissing, fc)
		}
	}
	return results, stillMissing, nil
}

func (f *Fetcher) fetchFrankfurter(ctx context.Context, date string, base string, symbols []string) (map[string]json.Number, string, error) {
	pathSeg := "latest"
	if date != "" {
		pathSeg = url.PathEscape(date)
	}
	q := url.Values{}
	q.Set("base", base)
	q.Set("symbols", strings.Join(symbols, ","))
	reqURL := fmt.Sprintf("%s/%s?%s", strings.TrimRight(f.frankfurterBase, "/"), pathSeg, q.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "LazyFin")

	resp, err := f.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("status %d", resp.StatusCode)
	}

	var body struct {
		Date  string                 `json:"date"`
		Rates map[string]json.Number `json:"rates"`
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, 1<<20))
	dec.UseNumber()
	if err := dec.Decode(&body); err != nil {
		return nil, "", err
	}
	dateStr := body.Date
	if dateStr == "" {
		dateStr = time.Now().Format("2006-01-02")
	}
	return body.Rates, dateStr, nil
}

func (f *Fetcher) fetchOpenERAPI(ctx context.Context, base string) (map[string]json.Number, string, error) {
	reqURL := fmt.Sprintf("%s/latest/%s", strings.TrimRight(f.erAPIBase, "/"), url.PathEscape(base))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "LazyFin")

	resp, err := f.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("status %d", resp.StatusCode)
	}

	var body struct {
		Result          string                 `json:"result"`
		TimeLastUpdate  string                 `json:"time_last_update_utc"`
		Rates           map[string]json.Number `json:"rates"`
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, 2<<20))
	dec.UseNumber()
	if err := dec.Decode(&body); err != nil {
		return nil, "", err
	}
	if body.Result != "" && body.Result != "success" {
		return nil, "", fmt.Errorf("er-api result=%s", body.Result)
	}
	dateStr := time.Now().Format("2006-01-02")
	if t, err := time.Parse(time.RFC1123Z, body.TimeLastUpdate); err == nil {
		dateStr = t.Format("2006-01-02")
	} else if t, err := time.Parse(time.RFC1123, body.TimeLastUpdate); err == nil {
		dateStr = t.Format("2006-01-02")
	}
	return body.Rates, dateStr, nil
}

// reciprocalToMicro converts `1 toCurrency = r fromCurrency` into `1 fromCurrency = (1/r) toCurrency` in 1e6 fixed-point micro units.
func reciprocalToMicro(n json.Number) (int64, error) {
	r, ok := new(big.Rat).SetString(strings.TrimSpace(n.String()))
	if !ok || r.Sign() <= 0 {
		return 0, fmt.Errorf("invalid rate %q", n.String())
	}
	inv := new(big.Rat).Inv(r)
	scaled := new(big.Rat).Mul(inv, big.NewRat(review.RateScale, 1))
	val := review.RoundHalfUp(scaled)
	if val <= 0 {
		return 0, fmt.Errorf("rate too small")
	}
	return val, nil
}
