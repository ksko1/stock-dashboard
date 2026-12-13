package main

import (
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"strings"
)

//go:embed web/index.html
var webFS embed.FS

// App holds server dependencies so handlers are easy to test.
type App struct {
	Store   *PortfolioStore
	Fetcher PriceFetcher
}

// NewMux registers the web UI and JSON API routes.
func (a *App) NewMux() http.Handler {
	mux := http.NewServeMux()

	indexHTML, err := fs.ReadFile(webFS, "web/index.html")
	if err != nil {
		panic(err)
	}

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})

	mux.HandleFunc("GET /api/portfolio", a.handleGetPortfolio)
	mux.HandleFunc("POST /api/portfolio", a.handleUpsertPortfolio)
	mux.HandleFunc("DELETE /api/portfolio/{code}", a.handleDeletePortfolio)
	mux.HandleFunc("GET /api/quote/{code}", a.handleGetQuote)

	return mux
}

func (a *App) handleGetPortfolio(w http.ResponseWriter, r *http.Request) {
	dashboard := BuildDashboard(r.Context(), a.Store, a.Fetcher)
	writeJSON(w, http.StatusOK, dashboard)
}

type upsertRequest struct {
	Code     string `json:"code"`
	Quantity int64  `json:"quantity"`
	AvgPrice int64  `json:"avgPrice"`
}

func (a *App) handleUpsertPortfolio(w http.ResponseWriter, r *http.Request) {
	var req upsertRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "잘못된 JSON 요청입니다")
		return
	}

	req.Code = strings.TrimSpace(req.Code)
	if !IsValidStockCode(req.Code) {
		writeError(w, http.StatusBadRequest, ErrInvalidStockCode.Error())
		return
	}
	if req.Quantity <= 0 {
		writeError(w, http.StatusBadRequest, ErrInvalidQuantity.Error())
		return
	}
	if req.AvgPrice < 0 {
		writeError(w, http.StatusBadRequest, ErrInvalidAvgPrice.Error())
		return
	}

	quote, err := a.Fetcher.FetchQuote(r.Context(), req.Code)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, ErrStockNotFound) || errors.Is(err, ErrInvalidStockCode) {
			status = http.StatusBadRequest
		}
		writeError(w, status, err.Error())
		return
	}

	holding := Holding{
		Code:     quote.Code,
		Name:     quote.Name,
		Quantity: req.Quantity,
		AvgPrice: req.AvgPrice,
	}
	if err := a.Store.Upsert(holding); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, holding)
}

func (a *App) handleDeletePortfolio(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.PathValue("code"))
	if err := a.Store.Delete(code); err != nil {
		if errors.Is(err, ErrHoldingNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"deleted": code})
}

func (a *App) handleGetQuote(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.PathValue("code"))
	quote, err := a.Fetcher.FetchQuote(r.Context(), code)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, ErrInvalidStockCode) || errors.Is(err, ErrStockNotFound) {
			status = http.StatusBadRequest
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, quote)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func main() {
	store, err := NewPortfolioStore("portfolio.json")
	if err != nil {
		log.Fatalf("포트폴리오 초기화 실패: %v", err)
	}

	app := &App{
		Store:   store,
		Fetcher: NewNaverPriceFetcher(),
	}

	addr := ":8080"
	log.Printf("국내 주식 대시보드 실행 중: http://localhost%s", addr)
	if err := http.ListenAndServe(addr, app.NewMux()); err != nil {
		log.Fatal(err)
	}
}
