package trading

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Toobit uses contract-count quantities and the native symbol form
// BTC-SWAP-USDT. This adapter intentionally supports USDT-M perpetuals only.

func toobitSide(side, positionSide string, reduceOnly bool) string {
	ps := strings.ToUpper(positionSide)
	if ps == "" || ps == "NET" {
		if reduceOnly {
			if side == "buy" { ps = "SHORT" } else { ps = "LONG" }
		} else if side == "buy" { ps = "LONG" } else { ps = "SHORT" }
	}
	if side == "buy" && ps == "LONG" { return "BUY_OPEN" }
	if side == "sell" && ps == "SHORT" { return "SELL_OPEN" }
	if side == "buy" && ps == "SHORT" { return "BUY_CLOSE" }
	return "SELL_CLOSE"
}

func toobitOrder(r map[string]any) Order {
	side := strings.ToUpper(str(r, "side"))
	outSide, posSide := "buy", "long"
	switch side {
	case "SELL_OPEN":
		outSide, posSide = "sell", "short"
	case "BUY_CLOSE":
		outSide, posSide = "buy", "short"
	case "SELL_CLOSE":
		outSide, posSide = "sell", "long"
	}
	typ := strings.ToLower(str(r, "type"))
	if typ == "stop_profit_loss" { typ = "stop" }
	if typ == "limit" && strings.EqualFold(str(r, "priceType"), "market") { typ = "market" }
	status := strings.ToLower(str(r, "status"))
	switch status {
	case "partially_filled", "order_partially_filled": status = "partially_filled"
	case "filled", "order_filled": status = "filled"
	case "canceled", "order_canceled": status = "canceled"
	case "expired", "order_expired": status = "expired"
	case "rejected", "order_rejected", "order_failed": status = "rejected"
	case "new", "order_new", "pending_new": status = "new"
	}
	o := Order{
		ID: str(r, "orderId"), ClientID: str(r, "clientOrderId"),
		Symbol: str(r, "symbol"), Side: outSide, Type: typ,
		Amount: firstText(r, "origQty", "quantity"),
		Price: str(r, "price"), Filled: firstText(r, "executedQty", "executeQty"),
		AvgPrice: str(r, "avgPrice"), Status: status,
		TriggerPrice: firstText(r, "stopPrice"),
		Time: firstText(r, "time", "updateTime"),
		ContractMultiplier: str(r, "contractMultiplier"),
		PositionSide: posSide,
		Algo: strings.EqualFold(str(r, "type"), "STOP_PROFIT_LOSS"),
		ReduceOnly: strings.HasSuffix(side, "_CLOSE"),
	}
	if o.Filled == "" { o.Filled = "0" }
	if strings.EqualFold(str(r, "type"), "STOP_PROFIT_LOSS") {
		switch str(r, "orderType") {
		case "STOP_LONG_PROFIT": o.Type = "take_profit"
		case "STOP_LONG_LOSS": o.Type = "stop_loss"
		case "STOP_SHORT_PROFIT": o.Type = "take_profit"
		case "STOP_SHORT_LOSS": o.Type = "stop_loss"
		}
	}
	if o.Algo { setExitTrigger(&o) }
	return o
}

func toobitAddDecimal(a, b string) string {
	x, okX := new(big.Rat).SetString(a)
	y, okY := new(big.Rat).SetString(b)
	if !okX { x = new(big.Rat) }
	if !okY { y = new(big.Rat) }
	scale := 8
	for _, raw := range []string{a, b} {
		if _, frac, ok := strings.Cut(raw, "."); ok && len(frac) > scale { scale = len(frac) }
	}
	return new(big.Rat).Add(x, y).FloatString(scale)
}

func (c *Client) toobitBalances(ctx context.Context) ([]Balance, error) {
	v, err := c.request(ctx, "GET", "/api/v1/futures/balance", values(), nil, "")
	if err != nil { return nil, err }
	rs, err := queryRows(v)
	if err != nil { return nil, err }
	out := make([]Balance, 0, len(rs))
	for _, r := range rs {
		b := Balance{Asset: firstText(r, "coin", "asset"), Total: str(r, "balance"), Free: str(r, "availableBalance")}
		if b.Asset == "" || !number(b.Total) || !number(b.Free) { return nil, errors.New("Invalid Toobit futures balance row") }
		b.Locked = toobitAddDecimal(str(r, "positionMargin"), str(r, "orderMargin"))
		out = append(out, b)
	}
	return out, nil
}

func (c *Client) toobitPositions(ctx context.Context, symbol string) ([]Position, error) {
	q := values()
	if symbol != "" { q.Set("symbol", symbol) }
	v, err := c.request(ctx, "GET", "/api/v1/futures/positions", q, nil, "")
	if err != nil { return nil, err }
	rs, err := queryRows(v)
	if err != nil { return nil, err }
	out := make([]Position, 0, len(rs))
	for _, r := range rs {
		amount := str(r, "position")
		if !positive(amount) { continue }
		side := strings.ToLower(str(r, "side"))
		margin := strings.ToLower(str(r, "marginType"))
		if margin == "crossed" { margin = "cross" }
		if margin != "cross" && margin != "isolated" { margin = "cross" }
		out = append(out, Position{
			Symbol: str(r, "symbol"), Side: side, Amount: amount,
			EntryPrice: str(r, "avgPrice"), MarkPrice: firstText(r, "markPrice", "lastPrice"),
			UnrealizedPnL: str(r, "unrealizedPnL"), MarginMode: margin,
			PositionSide: side, Leverage: str(r, "leverage"), LiquidationPrice: str(r, "flp"),
		})
	}
	return out, nil
}

type toobitFilter struct {
	FilterType string `json:"filterType"`
	MinQty string `json:"minQty"`
	MaxQty string `json:"maxQty"`
	StepSize string `json:"stepSize"`
	TickSize string `json:"tickSize"`
}

type toobitContractSpec struct {
	Symbol string `json:"symbol"`
	Status string `json:"status"`
	ContractMultiplier string `json:"contractMultiplier"`
	MinTradePrecision string `json:"minTradePrecision"`
	Filters []toobitFilter `json:"filters"`
}

func (c *Client) toobitContractSpecs(ctx context.Context) (map[string]toobitContractSpec, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.host+"/api/v1/exchangeInfo", nil)
	if err != nil { return nil, errors.New("Could not construct Toobit exchange-info request") }
	resp, err := c.http.Do(req)
	if err != nil { return nil, fmt.Errorf("Toobit exchange-info request failed: %s", c.redact(err.Error())) }
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024+1))
	if err != nil || len(body) > 4*1024*1024 { return nil, errors.New("Invalid Toobit exchange-info response") }
	if resp.StatusCode < 200 || resp.StatusCode >= 300 { return nil, fmt.Errorf("Toobit exchange-info returned HTTP %d", resp.StatusCode) }
	var info struct { Contracts []toobitContractSpec `json:"contracts"` }
	if err := json.Unmarshal(body, &info); err != nil { return nil, errors.New("Invalid Toobit exchange-info JSON") }
	out := make(map[string]toobitContractSpec, len(info.Contracts))
	for _, spec := range info.Contracts {
		if spec.Symbol != "" { out[spec.Symbol] = spec }
	}
	return out, nil
}

func toobitDecimalPlaces(raw string) int {
	_, frac, ok := strings.Cut(strings.TrimSpace(raw), ".")
	if !ok { return 0 }
	return len(strings.TrimRight(frac, "0"))
}

func toobitMultiple(value, step string) bool {
	v, okV := new(big.Rat).SetString(value)
	s, okS := new(big.Rat).SetString(step)
	if !okV || !okS || s.Sign() <= 0 { return false }
	ratio := new(big.Rat).Quo(v, s)
	return ratio.Denom().Cmp(big.NewInt(1)) == 0
}

func toobitValidateQuantity(spec toobitContractSpec, quantity string, reduceOnly bool) error {
	qty, ok := new(big.Rat).SetString(quantity)
	multiplier, okM := new(big.Rat).SetString(spec.ContractMultiplier)
	if !ok || !okM || qty.Sign() <= 0 || multiplier.Sign() <= 0 {
		return errors.New("Invalid Toobit contract quantity or multiplier")
	}
	if spec.MinTradePrecision != "" && toobitDecimalPlaces(quantity) > toobitDecimalPlaces(spec.MinTradePrecision) {
		return fmt.Errorf("Toobit contract quantity supports at most %d decimal places", toobitDecimalPlaces(spec.MinTradePrecision))
	}
	var lot *toobitFilter
	for i := range spec.Filters {
		if spec.Filters[i].FilterType == "LOT_SIZE" { lot = &spec.Filters[i]; break }
	}
	if lot == nil || !positive(lot.MinQty) || !positive(lot.StepSize) {
		return errors.New("Toobit contract quantity rules are unavailable")
	}
	underlying := new(big.Rat).Mul(qty, multiplier)
	if !reduceOnly {
		minQty, _ := new(big.Rat).SetString(lot.MinQty)
		if underlying.Cmp(minQty) < 0 {
			return errors.New("Order quantity is below Toobit's minimum contract size")
		}
		if positive(lot.MaxQty) {
			maxQty, _ := new(big.Rat).SetString(lot.MaxQty)
			if underlying.Cmp(maxQty) > 0 { return errors.New("Order quantity exceeds Toobit's maximum contract size") }
		}
	}
	step, _ := new(big.Rat).SetString(lot.StepSize)
	if new(big.Rat).Quo(underlying, step).Denom().Cmp(big.NewInt(1)) != 0 {
		return errors.New("Order quantity does not match Toobit's contract step size")
	}
	return nil
}

func toobitValidatePrice(spec toobitContractSpec, price string) error {
	if price == "" { return nil }
	var filter *toobitFilter
	for i := range spec.Filters {
		if spec.Filters[i].FilterType == "PRICE_FILTER" { filter = &spec.Filters[i]; break }
	}
	if filter == nil || !positive(filter.TickSize) {
		return errors.New("Toobit price tick size is unavailable")
	}
	if !toobitMultiple(price, filter.TickSize) {
		return errors.New("Limit price does not match Toobit's price tick size")
	}
	return nil
}

func (c *Client) toobitValidateOrder(ctx context.Context, r OrderRequest) error {
	specs, err := c.toobitContractSpecs(ctx)
	if err != nil { return err }
	spec, ok := specs[r.Symbol]
	if !ok || !positive(spec.ContractMultiplier) {
		return errors.New("Toobit contract specification is unavailable for this symbol")
	}
	switch strings.ToUpper(spec.Status) {
	case "TRADING":
	case "OPEN_FORBIDDEN":
		if !r.ReduceOnly { return errors.New("Toobit currently allows closing but not opening this contract") }
	case "CLOSE_FORBIDDEN":
		if r.ReduceOnly { return errors.New("Toobit currently allows opening but not closing this contract") }
	default:
		return fmt.Errorf("Toobit contract is not tradable (status: %s)", spec.Status)
	}
	if err := toobitValidateQuantity(spec, r.Amount, r.ReduceOnly); err != nil { return err }
	if r.Type == "limit" {
		if err := toobitValidatePrice(spec, r.Price); err != nil { return err }
	}
	return nil
}

func (c *Client) toobitTrades(ctx context.Context, symbol string) ([]Order, error) {
	if symbol == "" { return nil, nil } // Toobit requires a symbol for fill history.
	specs, err := c.toobitContractSpecs(ctx)
	if err != nil { return nil, err }
	multiplier := specs[symbol].ContractMultiplier
	if !positive(multiplier) {
		return nil, errors.New("Toobit contract multiplier is unavailable; fill-level PnL cannot be calculated safely")
	}
	v, err := c.request(ctx, "GET", "/api/v1/futures/userTrades", values("symbol", symbol, "limit", "1000", "startTime", strconv.FormatInt(time.Now().AddDate(0, 0, -90).UnixMilli(), 10)), nil, "")
	if err != nil { return nil, err }
	rs, err := queryRows(v)
	if err != nil { return nil, err }
	out := make([]Order, 0, len(rs))
	for _, r := range rs {
		side := strings.ToUpper(str(r, "side"))
		outSide, posSide := "buy", "long"
		switch side {
		case "SELL_OPEN": outSide, posSide = "sell", "short"
		case "BUY_CLOSE": outSide, posSide = "buy", "short"
		case "SELL_CLOSE": outSide, posSide = "sell", "long"
		}
		tradeID := firstText(r, "id", "tradeId")
		qty, price := firstText(r, "qty", "quantity"), str(r, "price")
		if tradeID == "" || !positive(qty) || !positive(price) { continue }
		commission := str(r, "commission")
		if commission == "" { commission = "0" }
		rebate := str(r, "makerRebate")
		if rebate == "" { rebate = "0" }
		netFee, feeErr := subtractDecimal(commission, rebate)
		if feeErr != nil { netFee = commission }
		out = append(out, Order{
			ID: tradeID, ClientID: str(r, "orderId"), Symbol: str(r, "symbol"),
			Side: outSide, PositionSide: posSide, Type: "trade",
			Amount: qty, Filled: qty, Price: price, AvgPrice: price,
			Status: "filled", Time: firstText(r, "time", "timestamp"), ContractMultiplier: multiplier,
			Fee: netFee, FeeAsset: str(r, "commissionAsset"),
			ReduceOnly: strings.HasSuffix(side, "_CLOSE"),
		})
	}
	return out, nil
}

func (c *Client) toobitOrders(ctx context.Context, symbol string, history bool) ([]Order, error) {
	if history && symbol != "" { return c.toobitTrades(ctx, symbol) }
	path := "/api/v1/futures/openOrders"
	if history { path = "/api/v1/futures/historyOrders" }
	q := values("limit", "1000")
	if symbol != "" { q.Set("symbol", symbol) }
	v, err := c.request(ctx, "GET", path, q, nil, "")
	if err != nil { return nil, err }
	rs, err := queryRows(v)
	if err != nil { return nil, err }
	out := make([]Order, 0, len(rs))
	for _, r := range rs {
		if str(r, "orderId") == "" { continue }
		out = append(out, toobitOrder(r))
	}
	return out, nil
}

func (c *Client) toobitEnsureMarginMode(ctx context.Context, symbol, mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" { return nil }
	if mode != "cross" && mode != "isolated" { return errors.New("Toobit margin mode must be cross or isolated") }
	settings, err := c.toobitLeverages(ctx, symbol)
	if err != nil { return err }
	if len(settings) > 0 && strings.EqualFold(settings[0].MarginMode, mode) { return nil }
	_, err = c.request(ctx, "POST", "/api/v1/futures/marginType", values("symbol", symbol, "marginType", strings.ToUpper(mode)), nil, "")
	return err
}

func (c *Client) toobitPlace(ctx context.Context, r OrderRequest) (Order, error) {
	if r.ReduceOnly && (r.PositionSide == "long" && r.Side != "sell" || r.PositionSide == "short" && r.Side != "buy") {
		return Order{}, errors.New("Toobit reduce-only side must close the selected position direction")
	}
	if err := c.toobitValidateOrder(ctx, r); err != nil { return Order{}, err }
	if err := c.toobitEnsureMarginMode(ctx, r.Symbol, r.MarginMode); err != nil { return Order{}, err }
	side := toobitSide(r.Side, r.PositionSide, r.ReduceOnly)
	q := values(
		"symbol", r.Symbol, "side", side, "type", "LIMIT",
		"quantity", r.Amount, "newClientOrderId", r.ClientID,
		"priceType", "INPUT",
	)
	if r.Type == "market" {
		q.Set("priceType", "MARKET")
	} else {
		q.Set("price", r.Price)
		q.Set("timeInForce", "GTC")
	}
	if r.stopLoss != "" { q.Set("stopLoss", r.stopLoss) }
	if r.takeProfit != "" { q.Set("takeProfit", r.takeProfit) }
	v, err := c.request(ctx, "POST", "/api/v1/futures/order", q, nil, r.ClientID)
	if err != nil { return Order{}, err }
	ack, err := c.acknowledged(v, "orderId", "clientOrderId", r.ClientID, true)
	if err != nil { return Order{}, err }
	return completeOrder(Order{ID: str(ack, "orderId"), ClientID: r.ClientID}, r), nil
}

func (c *Client) toobitCancel(ctx context.Context, o Order) error {
	if o.ID == "" { return errors.New("Toobit cancellation requires an exchange order ID") }
	v, err := c.request(ctx, "DELETE", "/api/v1/futures/cancelOrderByIds", values("ids", o.ID), nil, o.ClientID)
	if err != nil { return err }
	result := obj(v)["result"]
	for _, row := range rows(result) {
		code := str(row, "code")
		if code != "" && code != "200" && code != "0" {
			return &APIError{Exchange: Toobit, Code: c.redact(code), Message: "Toobit could not cancel order " + c.redact(str(row, "orderId"))}
		}
	}
	return nil
}

func (c *Client) toobitProtect(ctx context.Context, p Position, stopLoss, takeProfit string) ([]Order, error) {
	if stopLoss == "" && takeProfit == "" { return nil, errors.New("Enter a stop loss or take profit") }
	q := values("symbol", p.Symbol, "side", strings.ToUpper(p.Side))
	if stopLoss != "" { q.Set("stopLoss", stopLoss) }
	if takeProfit != "" { q.Set("takeProfit", takeProfit) }
	_, err := c.request(ctx, "POST", "/api/v1/futures/position/trading-stop", q, nil, "")
	if err != nil { return nil, err }
	// The write response has no order IDs. Confirm the new protective orders
	// are visible as ORDER_NEW before reporting protection as active.
	open, err := c.toobitOrders(ctx, p.Symbol, false)
	if err != nil {
		return nil, fmt.Errorf("Toobit accepted the TP/SL update but the protective orders could not be verified: %w", err)
	}
	var out []Order
	find := func(kind, price string) (Order, bool) {
		for _, o := range open {
			if !o.Algo || o.Type != kind || o.PositionSide != p.Side || !positive(o.TriggerPrice) || compare(o.TriggerPrice, price) != 0 || o.ID == "" {
				continue
			}
			if o.Status == "new" || o.Status == "active" {
				return o, true
			}
		}
		return Order{}, false
	}
	if stopLoss != "" {
		o, ok := find("stop_loss", stopLoss)
		if !ok { return out, errors.New("Toobit did not confirm the stop-loss order as active") }
		out = append(out, o)
	}
	if takeProfit != "" {
		o, ok := find("take_profit", takeProfit)
		if !ok { return out, errors.New("Toobit did not confirm the take-profit order as active") }
		out = append(out, o)
	}
	return out, nil
}

func (c *Client) toobitProtectOne(ctx context.Context, p Position, price, kind, id string) (Order, error) {
	var sl, tp string
	if kind == "stop_loss" { sl = price } else { tp = price }
	orders, err := c.toobitProtect(ctx, p, sl, tp)
	if err != nil { return Order{}, err }
	if len(orders) == 0 { return Order{}, errors.New("Toobit did not confirm the protection setting") }
	return orders[0], nil
}
