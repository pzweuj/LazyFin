package fx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetcherPrimaryAndFallback(t *testing.T) {
	frankSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 1 CNY = 0.1379310345 USD -> 1 USD = 7.25 CNY
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"amount":1.0,"base":"CNY","date":"2026-12-09","rates":{"USD":0.13793103448275862}}`))
	}))
	defer frankSrv.Close()

	erSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 1 CNY = 4.5 TWD -> 1 TWD = 0.222222 CNY
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":"success","time_last_update_utc":"Wed, 09 Dec 2026 00:00:01 +0000","rates":{"TWD":4.5}}`))
	}))
	defer erSrv.Close()

	f := &Fetcher{
		httpClient:      frankSrv.Client(),
		frankfurterBase: frankSrv.URL,
		erAPIBase:       erSrv.URL,
	}

	rates, missing, err := f.FetchLatestRates(context.Background(), "CNY", []string{"USD", "TWD"})
	if err != nil {
		t.Fatalf("FetchLatestRates failed: %v", err)
	}
	if len(missing) != 0 {
		t.Fatalf("expected 0 missing currencies, got %v", missing)
	}
	if rates["USD"].RateMicro != 7250000 {
		t.Fatalf("expected USD->CNY 7250000, got %d", rates["USD"].RateMicro)
	}
	if rates["TWD"].RateMicro != 222222 {
		t.Fatalf("expected TWD->CNY 222222, got %d", rates["TWD"].RateMicro)
	}
}

func TestFetcherHistoricalDateForPastYear(t *testing.T) {
	var seenPath string
	erCalled := false
	frankSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path + "?" + r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"amount":1.0,"base":"CNY","date":"2024-12-31","rates":{"USD":0.1369863}}`))
	}))
	defer frankSrv.Close()

	erSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		erCalled = true
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer erSrv.Close()

	f := &Fetcher{
		httpClient:      frankSrv.Client(),
		frankfurterBase: frankSrv.URL,
		erAPIBase:       erSrv.URL,
	}

	rates, missing, err := f.FetchRatesForYear(context.Background(), 2024, "CNY", []string{"USD", "TWD"})
	if err != nil {
		t.Fatalf("FetchRatesForYear failed: %v", err)
	}
	if seenPath != "/2024-12-31?base=CNY&symbols=USD" {
		t.Fatalf("expected historical ECB path filtering unsupported TWD, got %q", seenPath)
	}
	if erCalled {
		t.Fatalf("historical year fetch must NOT fall back to today's live open.er-api rates")
	}
	if _, ok := rates["USD"]; !ok || rates["USD"].RateDate != "2024-12-31" {
		t.Fatalf("expected 2024-12-31 USD rate, got %+v", rates["USD"])
	}
	if len(missing) != 1 || missing[0] != "TWD" {
		t.Fatalf("expected TWD listed as missing for historical ECB query, got %v", missing)
	}
}

func TestFetcherValidationAndRFC1123ZDateParsing(t *testing.T) {
	erSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":"success","time_last_update_utc":"Wed, 09 Dec 2026 00:00:01 +0000","rates":{"TWD":4.5}}`))
	}))
	defer erSrv.Close()

	f := &Fetcher{
		httpClient:      erSrv.Client(),
		frankfurterBase: erSrv.URL + "/unused",
		erAPIBase:       erSrv.URL,
	}

	// Reject malformed / path-traversal dates & invalid currency codes
	if _, _, err := f.FetchRatesForDate(context.Background(), "../latest", "CNY", []string{"USD"}); err == nil {
		t.Fatalf("expected path-traversal date to be rejected")
	}
	if _, _, err := f.FetchRatesForDate(context.Background(), "2024-13-40", "CNY", []string{"USD"}); err == nil {
		t.Fatalf("expected invalid calendar date to be rejected")
	}
	if _, _, err := f.FetchRatesForDate(context.Background(), "", "CNY?x=1", []string{"USD"}); err == nil {
		t.Fatalf("expected invalid currency code to be rejected")
	}

	// Verify open.er-api RFC1123Z date parses accurately as 2026-12-09 (not fallback to today)
	rates, missing, err := f.FetchLatestRates(context.Background(), "CNY", []string{"TWD"})
	if err != nil {
		t.Fatalf("FetchLatestRates TWD failed: %v", err)
	}
	if len(missing) != 0 {
		t.Fatalf("expected 0 missing, got %v", missing)
	}
	if rates["TWD"].RateDate != "2026-12-09" {
		t.Fatalf("expected RFC1123Z date parsed to 2026-12-09, got %q", rates["TWD"].RateDate)
	}
}
