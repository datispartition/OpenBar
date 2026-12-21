package trading

import (
	"strings"
	"testing"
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
