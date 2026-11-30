// Package price 提供行情数据源。
// 接口抽象，后续可替换/聚合 OKX、Coinbase 等数据源做喂价容错。
package price

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

type Feed interface {
	// Name 数据源名称
	Name() string
	// Price 拉取指定交易对最新价
	Price(ctx context.Context, symbol string) (float64, error)
	// Klines 拉取 K 线（interval 如 1s/1m/1h；endTimeMs=0 取最新）
	Klines(ctx context.Context, symbol, interval string, limit int, endTimeMs int64) ([]Kline, error)
}

// ---------- Binance 实现 ----------

type Binance struct {
	BaseURL string
	Client  *http.Client
}

func NewBinance() *Binance {
	return &Binance{
		BaseURL: "https://api.binance.com",
		Client: &http.Client{
			Timeout: 5 * time.Second,
			// 国内网络需走代理：设置环境变量 HTTPS_PROXY=http://127.0.0.1:7890
			Transport: &http.Transport{Proxy: http.ProxyFromEnvironment},
		},
	}
}

func (b *Binance) Name() string { return "binance" }

type binanceTicker struct {
	Symbol string `json:"symbol"`
	Price  string `json:"price"`
}

func (b *Binance) Price(ctx context.Context, symbol string) (float64, error) {
	url := fmt.Sprintf("%s/api/v3/ticker/price?symbol=%s", b.BaseURL, symbol)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := b.Client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("binance request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("binance status %d", resp.StatusCode)
	}
	var t binanceTicker
	if err := json.NewDecoder(resp.Body).Decode(&t); err != nil {
		return 0, err
	}
	var p float64
	if _, err := fmt.Sscanf(t.Price, "%f", &p); err != nil {
		return 0, fmt.Errorf("parse price %q: %w", t.Price, err)
	}
	return p, nil
}

// Kline K 线蜡烛。
type Kline struct {
	OpenTime  int64   `json:"openTime"`
	Open      float64 `json:"open"`
	High      float64 `json:"high"`
	Low       float64 `json:"low"`
	Close     float64 `json:"close"`
	Volume    float64 `json:"volume"` // 成交量（BTC）
	CloseTime int64   `json:"closeTime"`
}

// Ticker24h 24 小时行情统计（后台 K 线页头部用）。
type Ticker24h struct {
	LastPrice   float64 `json:"last"`
	ChangePrice float64 `json:"change"`
	ChangePct   float64 `json:"change_pct"`
	High        float64 `json:"high"`
	Low         float64 `json:"low"`
	Volume      float64 `json:"volume"`       // BTC
	QuoteVolume float64 `json:"quote_volume"` // USDT
}

// Ticker24h 拉取 24 小时行情统计。
func (b *Binance) Ticker24h(ctx context.Context, symbol string) (*Ticker24h, error) {
	url := fmt.Sprintf("%s/api/v3/ticker/24hr?symbol=%s", b.BaseURL, symbol)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := b.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("binance request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("binance status %d", resp.StatusCode)
	}
	var raw struct {
		LastPrice          string `json:"lastPrice"`
		PriceChange        string `json:"priceChange"`
		PriceChangePercent string `json:"priceChangePercent"`
		HighPrice          string `json:"highPrice"`
		LowPrice           string `json:"lowPrice"`
		Volume             string `json:"volume"`
		QuoteVolume        string `json:"quoteVolume"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, err
	}
	return &Ticker24h{
		LastPrice: toFloat(raw.LastPrice), ChangePrice: toFloat(raw.PriceChange),
		ChangePct: toFloat(raw.PriceChangePercent), High: toFloat(raw.HighPrice),
		Low: toFloat(raw.LowPrice), Volume: toFloat(raw.Volume), QuoteVolume: toFloat(raw.QuoteVolume),
	}, nil
}

// Klines 拉取 K 线（interval 如 1s/1m/5m/1h）。
// endTimeMs 为 0 表示取最新数据；否则取该时刻之前的数据（分段拉取用）。
func (b *Binance) Klines(ctx context.Context, symbol, interval string, limit int, endTimeMs int64) ([]Kline, error) {
	url := fmt.Sprintf("%s/api/v3/klines?symbol=%s&interval=%s&limit=%d",
		b.BaseURL, symbol, interval, limit)
	if endTimeMs > 0 {
		url += fmt.Sprintf("&endTime=%d", endTimeMs)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := b.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("binance request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("binance status %d", resp.StatusCode)
	}
	// Binance 返回数组数组的 JSON
	var rows [][]any
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		return nil, err
	}
	ks := make([]Kline, 0, len(rows))
	for _, r := range rows {
		if len(r) < 7 {
			continue
		}
		// 各列: [openTime, open, high, low, close, volume, closeTime, ...]（数字为字符串）
		k := Kline{}
		k.OpenTime = toInt64(r[0])
		k.Open = toFloat(r[1])
		k.High = toFloat(r[2])
		k.Low = toFloat(r[3])
		k.Close = toFloat(r[4])
		k.Volume = toFloat(r[5])
		k.CloseTime = toInt64(r[6])
		ks = append(ks, k)
	}
	return ks, nil
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case string:
		var n int64
		fmt.Sscanf(x, "%d", &n)
		return n
	}
	return 0
}

func toFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		var f float64
		fmt.Sscanf(x, "%f", &f)
		return f
	}
	return 0
}
