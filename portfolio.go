package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var (
	ErrInvalidQuantity = errors.New("보유 수량은 1주 이상이어야 합니다")
	ErrInvalidAvgPrice = errors.New("평균 매수가는 0원 이상이어야 합니다")
	ErrHoldingNotFound = errors.New("등록되지 않은 종목입니다")
)

// Holding represents a user's stock holding saved in portfolio.json.
type Holding struct {
	Code      string `json:"code"`
	Name      string `json:"name"`
	Quantity  int64  `json:"quantity"`
	AvgPrice  int64  `json:"avgPrice"`
	UpdatedAt string `json:"updatedAt"`
}

// PortfolioStore manages holdings in memory and persists them to a JSON file.
type PortfolioStore struct {
	mu       sync.RWMutex
	filePath string
	holdings []Holding
}

// NewPortfolioStore loads holdings from filePath, or starts empty if the file does not exist.
func NewPortfolioStore(filePath string) (*PortfolioStore, error) {
	store := &PortfolioStore{
		filePath: filePath,
		holdings: []Holding{},
	}

	data, err := os.ReadFile(filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store, nil
		}
		return nil, fmt.Errorf("포트폴리오 파일 읽기 실패: %w", err)
	}

	if len(data) == 0 {
		return store, nil
	}

	var loaded []Holding
	if err := json.Unmarshal(data, &loaded); err != nil {
		return nil, fmt.Errorf("포트폴리오 JSON 파싱 실패: %w", err)
	}
	store.holdings = loaded
	return store, nil
}

// List returns a copy of all registered holdings.
func (s *PortfolioStore) List() []Holding {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]Holding, len(s.holdings))
	copy(out, s.holdings)
	return out
}

// Upsert adds a new holding or updates quantity/avgPrice if the code already exists.
func (s *PortfolioStore) Upsert(h Holding) error {
	if !IsValidStockCode(h.Code) {
		return ErrInvalidStockCode
	}
	if h.Quantity <= 0 {
		return ErrInvalidQuantity
	}
	if h.AvgPrice < 0 {
		return ErrInvalidAvgPrice
	}

	h.UpdatedAt = time.Now().Format(time.RFC3339)

	s.mu.Lock()
	defer s.mu.Unlock()

	updated := make([]Holding, len(s.holdings))
	copy(updated, s.holdings)

	found := false
	for i := range updated {
		if updated[i].Code == h.Code {
			updated[i] = h
			found = true
			break
		}
	}
	if !found {
		updated = append(updated, h)
	}

	if err := s.saveLocked(updated); err != nil {
		return err
	}
	s.holdings = updated
	return nil
}

// Delete removes a holding by stock code.
func (s *PortfolioStore) Delete(code string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i, h := range s.holdings {
		if h.Code == code {
			idx = i
			break
		}
	}
	if idx == -1 {
		return ErrHoldingNotFound
	}

	updated := make([]Holding, 0, len(s.holdings)-1)
	updated = append(updated, s.holdings[:idx]...)
	updated = append(updated, s.holdings[idx+1:]...)

	if err := s.saveLocked(updated); err != nil {
		return err
	}
	s.holdings = updated
	return nil
}

func (s *PortfolioStore) saveLocked(holdings []Holding) error {
	dir := filepath.Dir(s.filePath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("저장 폴더 생성 실패: %w", err)
		}
	}

	data, err := json.MarshalIndent(holdings, "", "  ")
	if err != nil {
		return fmt.Errorf("포트폴리오 직렬화 실패: %w", err)
	}

	if err := os.WriteFile(s.filePath, data, 0o644); err != nil {
		return fmt.Errorf("포트폴리오 저장 실패: %w", err)
	}
	return nil
}

// HoldingView combines a saved holding with its live quote and profit calculations.
type HoldingView struct {
	Code         string  `json:"code"`
	Name         string  `json:"name"`
	Market       string  `json:"market"`
	Quantity     int64   `json:"quantity"`
	AvgPrice     int64   `json:"avgPrice"`
	CurrentPrice int64   `json:"currentPrice"`
	Change       int64   `json:"change"`
	ChangeRate   float64 `json:"changeRate"`
	MarketStatus string  `json:"marketStatus"`
	BuyAmount    int64   `json:"buyAmount"`
	EvalAmount   int64   `json:"evalAmount"`
	ProfitLoss   int64   `json:"profitLoss"`
	ProfitRate   float64 `json:"profitRate"`
	QuoteError   string  `json:"quoteError,omitempty"`
}

// PortfolioSummary aggregates total amounts and return rate across holdings.
type PortfolioSummary struct {
	TotalBuyAmount  int64   `json:"totalBuyAmount"`
	TotalEvalAmount int64   `json:"totalEvalAmount"`
	TotalProfitLoss int64   `json:"totalProfitLoss"`
	TotalProfitRate float64 `json:"totalProfitRate"`
}

// DashboardResponse is returned by GET /api/portfolio.
type DashboardResponse struct {
	Summary   PortfolioSummary `json:"summary"`
	Holdings  []HoldingView    `json:"holdings"`
	FetchedAt string           `json:"fetchedAt"`
}

// BuildDashboard fetches live quotes concurrently for all holdings and computes totals.
func BuildDashboard(ctx context.Context, store *PortfolioStore, fetcher PriceFetcher) DashboardResponse {
	holdings := store.List()
	views := make([]HoldingView, len(holdings))

	var wg sync.WaitGroup
	for i, h := range holdings {
		wg.Add(1)
		go func(idx int, holding Holding) {
			defer wg.Done()

			view := HoldingView{
				Code:      holding.Code,
				Name:      holding.Name,
				Quantity:  holding.Quantity,
				AvgPrice:  holding.AvgPrice,
				BuyAmount: holding.Quantity * holding.AvgPrice,
			}

			quote, err := fetcher.FetchQuote(ctx, holding.Code)
			if err != nil {
				view.QuoteError = err.Error()
				views[idx] = view
				return
			}

			if quote.Name != "" {
				view.Name = quote.Name
			}
			view.Market = quote.Market
			view.CurrentPrice = quote.Price
			view.Change = quote.Change
			view.ChangeRate = quote.ChangeRate
			view.MarketStatus = quote.MarketStatus
			view.EvalAmount = holding.Quantity * quote.Price

			if holding.AvgPrice > 0 {
				view.ProfitLoss = view.EvalAmount - view.BuyAmount
				view.ProfitRate = float64(view.ProfitLoss) / float64(view.BuyAmount) * 100
			}
			views[idx] = view
		}(i, h)
	}
	wg.Wait()

	var summary PortfolioSummary
	for _, v := range views {
		summary.TotalEvalAmount += v.EvalAmount
		if v.AvgPrice > 0 && v.QuoteError == "" {
			summary.TotalBuyAmount += v.BuyAmount
		}
	}
	if summary.TotalBuyAmount > 0 {
		summary.TotalProfitLoss = summary.TotalEvalAmount - summary.TotalBuyAmount
		summary.TotalProfitRate = float64(summary.TotalProfitLoss) / float64(summary.TotalBuyAmount) * 100
	}

	return DashboardResponse{
		Summary:   summary,
		Holdings:  views,
		FetchedAt: time.Now().Format("2006-01-02 15:04:05"),
	}
}
