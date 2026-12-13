package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestNaverPriceFetcher(t *testing.T) {
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/stock/005930/basic":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"itemCode": "005930",
				"stockName": "삼성전자",
				"stockExchangeName": "KOSPI",
				"closePrice": "179,500",
				"compareToPreviousClosePrice": "-7,400",
				"compareToPreviousPrice": {"code": "5", "name": "FALLING"},
				"fluctuationsRatio": "-3.96",
				"marketStatus": "CLOSE",
				"localTradedAt": "2026-12-11T20:20:23+09:00"
			}`))
		case "/api/stock/999999/basic":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"code":"StockConflict"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockServer.Close()

	fetcher := &NaverPriceFetcher{
		BaseURL:    mockServer.URL,
		HTTPClient: mockServer.Client(),
	}

	q, err := fetcher.FetchQuote(context.Background(), "005930")
	if err != nil {
		t.Fatalf("FetchQuote(005930) error = %v", err)
	}
	if q.Name != "삼성전자" || q.Price != 179500 || q.Change != -7400 || q.ChangeRate != -3.96 {
		t.Fatalf("unexpected quote: %+v", q)
	}

	if _, err := fetcher.FetchQuote(context.Background(), "999999"); err != ErrStockNotFound {
		t.Fatalf("expected ErrStockNotFound, got %v", err)
	}

	if _, err := fetcher.FetchQuote(context.Background(), "abc"); err != ErrInvalidStockCode {
		t.Fatalf("expected ErrInvalidStockCode, got %v", err)
	}
}

type stubFetcher struct {
	quotes map[string]Quote
}

func (s *stubFetcher) FetchQuote(_ context.Context, code string) (Quote, error) {
	q, ok := s.quotes[code]
	if !ok {
		return Quote{}, ErrStockNotFound
	}
	return q, nil
}

func TestAppLifecycle(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "portfolio.json")
	store, err := NewPortfolioStore(storePath)
	if err != nil {
		t.Fatalf("NewPortfolioStore error = %v", err)
	}

	app := &App{
		Store: store,
		Fetcher: &stubFetcher{
			quotes: map[string]Quote{
				"005930": {
					Code:       "005930",
					Name:       "삼성전자",
					Market:     "KOSPI",
					Price:      80000,
					Change:     1000,
					ChangeRate: 1.27,
				},
			},
		},
	}
	handler := app.NewMux()

	// 1. Register a holding via POST /api/portfolio
	body := bytes.NewBufferString(`{"code":"005930","quantity":10,"avgPrice":70000}`)
	req := httptest.NewRequest(http.MethodPost, "/api/portfolio", body)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/portfolio status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// 2. Fetch dashboard via GET /api/portfolio
	req = httptest.NewRequest(http.MethodGet, "/api/portfolio", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/portfolio status = %d", rec.Code)
	}

	var dash DashboardResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &dash); err != nil {
		t.Fatalf("unmarshal dashboard error = %v", err)
	}
	if len(dash.Holdings) != 1 {
		t.Fatalf("expected 1 holding, got %d", len(dash.Holdings))
	}
	if dash.Summary.TotalBuyAmount != 700000 || dash.Summary.TotalEvalAmount != 800000 || dash.Summary.TotalProfitLoss != 100000 {
		t.Fatalf("unexpected summary: %+v", dash.Summary)
	}

	// 3. Reload store from disk to verify persistence
	reloaded, err := NewPortfolioStore(storePath)
	if err != nil {
		t.Fatalf("reload store error = %v", err)
	}
	if len(reloaded.List()) != 1 {
		t.Fatalf("expected 1 persisted holding, got %d", len(reloaded.List()))
	}

	// 4. Delete via DELETE /api/portfolio/005930
	req = httptest.NewRequest(http.MethodDelete, "/api/portfolio/005930", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/portfolio/005930 status = %d", rec.Code)
	}
	if len(store.List()) != 0 {
		t.Fatalf("expected 0 holdings after delete, got %d", len(store.List()))
	}
}
