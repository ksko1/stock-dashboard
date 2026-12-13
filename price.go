package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var (
	ErrInvalidStockCode = errors.New("종목코드는 6자리 숫자여야 합니다 (예: 005930)")
	ErrStockNotFound    = errors.New("해당 종목을 찾을 수 없습니다")
)

// Quote represents the latest price snapshot for a domestic stock or ETF.
type Quote struct {
	Code         string  `json:"code"`
	Name         string  `json:"name"`
	Market       string  `json:"market"`
	Price        int64   `json:"price"`
	Change       int64   `json:"change"`
	ChangeRate   float64 `json:"changeRate"`
	MarketStatus string  `json:"marketStatus"`
	TradedAt     string  `json:"tradedAt"`
}

// PriceFetcher abstracts how stock quotes are retrieved so another source
// (such as KIS Open API) can be swapped in later without changing handlers.
type PriceFetcher interface {
	FetchQuote(ctx context.Context, code string) (Quote, error)
}

// NaverPriceFetcher fetches domestic stock/ETF quotes from Naver mobile stock API.
type NaverPriceFetcher struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewNaverPriceFetcher returns a configured NaverPriceFetcher.
func NewNaverPriceFetcher() *NaverPriceFetcher {
	return &NaverPriceFetcher{
		BaseURL: "https://m.stock.naver.com",
		HTTPClient: &http.Client{
			Timeout: 5 * time.Second,
		},
	}
}

type naverBasicResponse struct {
	ItemCode                    string `json:"itemCode"`
	StockName                   string `json:"stockName"`
	StockExchangeName           string `json:"stockExchangeName"`
	ClosePrice                  string `json:"closePrice"`
	CompareToPreviousClosePrice string `json:"compareToPreviousClosePrice"`
	CompareToPreviousPrice      struct {
		Code string `json:"code"`
		Name string `json:"name"`
	} `json:"compareToPreviousPrice"`
	FluctuationsRatio string `json:"fluctuationsRatio"`
	MarketStatus      string `json:"marketStatus"`
	LocalTradedAt     string `json:"localTradedAt"`
}

// IsValidStockCode checks whether code is a 6-digit KRX ticker code.
func IsValidStockCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

// FetchQuote retrieves the current quote for a 6-digit domestic stock code.
func (f *NaverPriceFetcher) FetchQuote(ctx context.Context, code string) (Quote, error) {
	code = strings.TrimSpace(code)
	if !IsValidStockCode(code) {
		return Quote{}, ErrInvalidStockCode
	}

	baseURL := strings.TrimRight(f.BaseURL, "/")
	url := fmt.Sprintf("%s/api/stock/%s/basic", baseURL, code)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Quote{}, fmt.Errorf("시세 요청 생성 실패: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")

	resp, err := f.HTTPClient.Do(req)
	if err != nil {
		return Quote{}, fmt.Errorf("시세 서버 연결 실패: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusConflict {
		return Quote{}, ErrStockNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return Quote{}, fmt.Errorf("시세 서버 응답 오류 (HTTP %d)", resp.StatusCode)
	}

	var raw naverBasicResponse
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return Quote{}, fmt.Errorf("시세 응답 파싱 실패: %w", err)
	}
	if raw.StockName == "" || raw.ClosePrice == "" {
		return Quote{}, ErrStockNotFound
	}

	price, err := parseCommaInt(raw.ClosePrice)
	if err != nil {
		return Quote{}, fmt.Errorf("현재가 파싱 실패: %w", err)
	}

	change, err := parseCommaInt(raw.CompareToPreviousClosePrice)
	if err != nil {
		change = 0
	}
	if raw.CompareToPreviousPrice.Name == "FALLING" && change > 0 {
		change = -change
	}

	changeRate, err := strconv.ParseFloat(strings.TrimSpace(raw.FluctuationsRatio), 64)
	if err != nil {
		changeRate = 0
	}
	if raw.CompareToPreviousPrice.Name == "FALLING" && changeRate > 0 {
		changeRate = -changeRate
	}

	return Quote{
		Code:         code,
		Name:         raw.StockName,
		Market:       raw.StockExchangeName,
		Price:        price,
		Change:       change,
		ChangeRate:   changeRate,
		MarketStatus: raw.MarketStatus,
		TradedAt:     raw.LocalTradedAt,
	}, nil
}

func parseCommaInt(s string) (int64, error) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(s), ",", "")
	if cleaned == "" {
		return 0, errors.New("empty number")
	}
	return strconv.ParseInt(cleaned, 10, 64)
}
