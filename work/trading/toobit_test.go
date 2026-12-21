package trading

import (
	"strings"
	"testing"
	"net/http"
	"net/http/httptest"
	"encoding/hex"
	"context"
	"time"
	"io"
)

func TestToobitProfileIsUSDTPerpetualOnly(t *testing.T) {
	if got := SupportedMarkets(Toobit); len(got) != 1 || got[0] != Perpetual {
		t.Fatalf("SupportedMarkets(Toobit) = %v", got)
	}
	if err := (Config{Exchange: Toobit, Market: Spot, APIKey: "key", Secret: "secret"}).Validate(); err == nil {
		t.Fatal("Toobit spot profile unexpectedly validated")
	}
	if err := (Config{Exchange: Toobit, Market: Perpetual, Demo: true, APIKey: "key", Secret: "secret"}).Validate(); err == nil || !strings.Contains(err.Error(), "does not provide a public API testnet") {
		t.Fatalf("Toobit demo validation = %v", err)
	}
	if err := (Config{Exchange: Toobit, Market: Perpetual, APIKey: "key", Secret: "secret"}).Validate(); err != nil {
		t.Fatalf("live Toobit profile: %v", err)
	}
}

func TestToobitNativeSymbolValidation(t *testing.T) {
	c := Client{cfg: Config{Exchange: Toobit, Market: Perpetual}}
	if err := c.validateSymbol("BTC-SWAP-USDT"); err != nil {
		t.Fatal(err)
	}
	for _, symbol := range []string{"BTCUSDT", "BTC-SWAP-USDC", "BTC-USDT-SWAP"} {
		if err := c.validateSymbol(symbol); err == nil {
			t.Errorf("accepted unsupported Toobit symbol %q", symbol)
		}
	}
}

func TestToobitSideMapping(t *testing.T) {
	cases := []struct{ side, position string; reduce bool; want string }{
		{"buy", "long", false, "BUY_OPEN"},
		{"sell", "short", false, "SELL_OPEN"},
		{"buy", "short", true, "BUY_CLOSE"},
		{"sell", "long", true, "SELL_CLOSE"},
		{"buy", "net", false, "BUY_OPEN"},
		{"sell", "net", false, "SELL_OPEN"},
	}
	for _, tc := range cases {
		if got := toobitSide(tc.side, tc.position, tc.reduce); got != tc.want {
			t.Errorf("toobitSide(%q,%q,%v) = %q, want %q", tc.side, tc.position, tc.reduce, got, tc.want)
		}
	}
}

func TestToobitOrderMapping(t *testing.T) {
	o := toobitOrder(map[string]any{
		"orderId": "123", "clientOrderId": "ob123", "symbol": "BTC-SWAP-USDT",
		"side": "SELL_OPEN", "type": "LIMIT", "origQty": "3", "executedQty": "2",
		"avgPrice": "50000", "status": "PARTIALLY_FILLED", "time": "1760000000000",
	})
	if o.ID != "123" || o.Side != "sell" || o.PositionSide != "short" || o.Amount != "3" || o.Filled != "2" || o.Status != "partially_filled" {
		t.Fatalf("unexpected Toobit order mapping: %+v", o)
	}
}

func TestToobitRequestSignatureAndAPIKeyHeader(t *testing.T) {
	const secret = "test-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-BB-APIKEY"); got != "test-key" {
			t.Errorf("X-BB-APIKEY = %q", got)
		}
		q := r.URL.Query()
		sig := q.Get("signature")
		q.Del("signature")
		want := hex.EncodeToString(mac(secret, q.Encode()))
		if sig != want { t.Errorf("signature = %q, want %q", sig, want) }
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200,"msg":"success","data":[]}`))
	}))
	defer server.Close()
	c := &Client{
		cfg: Config{Exchange: Toobit, Market: Perpetual, APIKey: "test-key", Secret: secret},
		http: server.Client(), host: server.URL,
		now: func() time.Time { return time.UnixMilli(1760000000000) },
	}
	v, err := c.request(context.Background(), "GET", "/api/v1/futures/balance", values("category", "USDT"), nil, "")
	if err != nil { t.Fatal(err) }
	m, ok := v.(map[string]any)
	if !ok || str(m, "code") != "200" { t.Fatalf("unexpected response: %#v", v) }
}

func TestToobitOrderRequestSignatureIncludesBody(t *testing.T) {
	const secret = "test-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		q := r.URL.Query()
		sig := q.Get("signature")
		q.Del("signature")
		want := hex.EncodeToString(mac(secret, q.Encode()+string(body)))
		if sig != want { t.Errorf("signature = %q, want %q", sig, want) }
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200,"msg":"success"}`))
	}))
	defer server.Close()
	c := &Client{
		cfg: Config{Exchange: Toobit, Market: Perpetual, APIKey: "test-key", Secret: secret},
		http: server.Client(), host: server.URL,
		now: func() time.Time { return time.UnixMilli(1760000000000) },
	}
	_, err := c.request(context.Background(), "POST", "/api/v1/test", values("symbol", "BTC-SWAP-USDT"), map[string]any{"side":"BUY_OPEN"}, "ob123")
	if err != nil { t.Fatal(err) }
}

func TestToobitContractQuantityRules(t *testing.T) {
	spec := toobitContractSpec{
		Symbol:"SOL-SWAP-USDT", Status:"TRADING", ContractMultiplier:"0.01", MinTradePrecision:"0.1",
		Filters:[]toobitFilter{
			{FilterType:"LOT_SIZE", MinQty:"0.001", MaxQty:"100", StepSize:"0.0001"},
			{FilterType:"PRICE_FILTER", TickSize:"0.01"},
		},
	}
	if err := toobitValidateQuantity(spec, "0.1", false); err != nil {
		t.Fatalf("valid opening quantity rejected: %v", err)
	}
	if err := toobitValidateQuantity(spec, "0.01", false); err == nil {
		t.Fatal("opening quantity below minQty accepted")
	}
	if err := toobitValidateQuantity(spec, "0.01", true); err != nil {
		t.Fatalf("valid reduce-only dust closure rejected: %v", err)
	}
	if err := toobitValidateQuantity(spec, "0.15", false); err == nil {
		t.Fatal("quantity with too many decimals accepted")
	}
	if err := toobitValidatePrice(spec, "100.01"); err != nil {
		t.Fatalf("valid price tick rejected: %v", err)
	}
	if err := toobitValidatePrice(spec, "100.015"); err == nil {
		t.Fatal("price not aligned to tick size accepted")
	}
}
