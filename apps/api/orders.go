package main

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

type LimitOrder struct {
	ID               string  `json:"id"`
	TelegramID       int64   `json:"telegramId,omitempty"`
	TraderAddress    string  `json:"traderAddress"`
	LaunchID         string  `json:"launchId"`
	Symbol           string  `json:"symbol"`
	OrderType        string  `json:"orderType"` // LIMIT_BUY | TAKE_PROFIT | STOP_LOSS
	TriggerPriceUsdc float64 `json:"triggerPriceUsdc"`
	TriggerMcapUsdc  float64 `json:"triggerMcapUsdc"`
	AmountUsdc       float64 `json:"amountUsdc"`
	SellPct          float64 `json:"sellPct"`
	Status           string  `json:"status"` // OPEN | FILLED | CANCELLED | FAILED
	TxHash           string  `json:"txHash,omitempty"`
	FilledPriceUsdc  float64 `json:"filledPriceUsdc,omitempty"`
	ErrorMsg         string  `json:"errorMsg,omitempty"`
	CreatedAt        int64   `json:"createdAt"`
	UpdatedAt        int64   `json:"updatedAt"`
}

type CreateOrderInput struct {
	TelegramID      int64   `json:"-"`
	TraderAddress   string  `json:"traderAddress"`
	LaunchID        string  `json:"launchId"`
	OrderType       string  `json:"orderType"`
	TriggerMcapUsdc float64 `json:"triggerMcapUsdc"`
	AmountUsdc      float64 `json:"amountUsdc"`
	SellPct         float64 `json:"sellPct"`
}

type PriceAlert struct {
	ID             string  `json:"id"`
	TelegramID     int64   `json:"telegramId"`
	LaunchID       string  `json:"launchId"`
	Symbol         string  `json:"symbol"`
	Direction      string  `json:"direction"` // ABOVE | BELOW
	TargetMcapUsdc float64 `json:"targetMcapUsdc"`
	Active         bool    `json:"active"`
	CreatedAt      int64   `json:"createdAt"`
}

func (e *Engine) CreateLimitOrder(in CreateOrderInput) (*LimitOrder, error) {
	if !evmAddrRe.MatchString(in.TraderAddress) {
		return nil, errors.New("valid 0x traderAddress required")
	}
	in.OrderType = strings.ToUpper(strings.TrimSpace(in.OrderType))
	if in.OrderType != "LIMIT_BUY" && in.OrderType != "TAKE_PROFIT" && in.OrderType != "STOP_LOSS" {
		return nil, errors.New("orderType must be LIMIT_BUY, TAKE_PROFIT, or STOP_LOSS")
	}
	if in.TriggerMcapUsdc <= 0 || math.IsNaN(in.TriggerMcapUsdc) || math.IsInf(in.TriggerMcapUsdc, 0) {
		return nil, errors.New("positive triggerMcapUsdc required")
	}

	l, err := e.getLaunch(in.LaunchID)
	if err != nil {
		return nil, err
	}
	if l == nil {
		return nil, errors.New("launch not found")
	}

	if in.OrderType == "LIMIT_BUY" {
		if in.AmountUsdc <= 0 {
			return nil, errors.New("positive amountUsdc required for LIMIT_BUY")
		}
		in.SellPct = 0
	} else {
		if in.SellPct <= 0 || in.SellPct > 100 {
			return nil, errors.New("sellPct must be between 1 and 100")
		}
		in.AmountUsdc = 0
	}

	triggerPrice := in.TriggerMcapUsdc / math.Max(1, l.TotalSupply)
	now := time.Now().UnixMilli()
	ord := &LimitOrder{
		ID:               uid("ord"),
		TelegramID:       in.TelegramID,
		TraderAddress:    toEIP55Address(in.TraderAddress),
		LaunchID:         l.ID,
		Symbol:           l.Symbol,
		OrderType:        in.OrderType,
		TriggerPriceUsdc: triggerPrice,
		TriggerMcapUsdc:  in.TriggerMcapUsdc,
		AmountUsdc:       in.AmountUsdc,
		SellPct:          in.SellPct,
		Status:           "OPEN",
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	_, err = e.db.Exec(`INSERT INTO limit_orders (
		id, telegram_id, trader_address, launch_id, order_type, trigger_price_usdc, trigger_mcap_usdc,
		amount_usdc, sell_pct, status, tx_hash, filled_price_usdc, error_msg, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'OPEN', '', 0, '', ?, ?)`,
		ord.ID, ord.TelegramID, ord.TraderAddress, ord.LaunchID, ord.OrderType,
		ord.TriggerPriceUsdc, ord.TriggerMcapUsdc, ord.AmountUsdc, ord.SellPct, now, now,
	)
	if err != nil {
		return nil, err
	}

	e.hub.Publish("ORDER_CREATED", ord)
	go e.EvaluateOrdersForLaunch(l.ID)
	return ord, nil
}

func (e *Engine) ListLimitOrders(traderAddress, launchID, status string) ([]LimitOrder, error) {
	var conds []string
	var args []any
	if traderAddress != "" {
		conds = append(conds, "LOWER(o.trader_address) = LOWER(?)")
		args = append(args, traderAddress)
	}
	if launchID != "" {
		conds = append(conds, "o.launch_id = ?")
		args = append(args, launchID)
	}
	if status != "" && status != "ALL" {
		conds = append(conds, "o.status = ?")
		args = append(args, strings.ToUpper(status))
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}
	rows, err := e.db.Query(`
		SELECT o.id, o.telegram_id, o.trader_address, o.launch_id, COALESCE(l.symbol, ''),
		       o.order_type, o.trigger_price_usdc, o.trigger_mcap_usdc, o.amount_usdc, o.sell_pct,
		       o.status, o.tx_hash, o.filled_price_usdc, o.error_msg, o.created_at, o.updated_at
		FROM limit_orders o
		LEFT JOIN launches l ON l.id = o.launch_id
		`+where+` ORDER BY o.created_at DESC LIMIT 60`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]LimitOrder, 0, 16)
	for rows.Next() {
		var o LimitOrder
		if rows.Scan(&o.ID, &o.TelegramID, &o.TraderAddress, &o.LaunchID, &o.Symbol,
			&o.OrderType, &o.TriggerPriceUsdc, &o.TriggerMcapUsdc, &o.AmountUsdc, &o.SellPct,
			&o.Status, &o.TxHash, &o.FilledPriceUsdc, &o.ErrorMsg, &o.CreatedAt, &o.UpdatedAt) == nil {
			out = append(out, o)
		}
	}
	return out, nil
}

func (e *Engine) CancelLimitOrder(id, traderAddress string) error {
	now := time.Now().UnixMilli()
	var res sql.Result
	var err error
	if traderAddress != "" {
		res, err = e.db.Exec(`UPDATE limit_orders SET status='CANCELLED', updated_at=?
			WHERE id=? AND LOWER(trader_address)=LOWER(?) AND status='OPEN'`, now, id, traderAddress)
	} else {
		res, err = e.db.Exec(`UPDATE limit_orders SET status='CANCELLED', updated_at=?
			WHERE id=? AND status='OPEN'`, now, id)
	}
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errors.New("open order not found")
	}
	return nil
}

// EvaluateOrdersForLaunch checks all OPEN orders and active alerts against current market cap.
func (e *Engine) EvaluateOrdersForLaunch(launchID string) {
	l, err := e.getLaunch(launchID)
	if err != nil || l == nil {
		return
	}

	orders, err := e.ListLimitOrders("", launchID, "OPEN")
	if err == nil {
		for _, ord := range orders {
			triggered := false
			switch ord.OrderType {
			case "LIMIT_BUY":
				triggered = l.MarketCapUsdc <= ord.TriggerMcapUsdc*1.0001
			case "TAKE_PROFIT":
				triggered = l.MarketCapUsdc >= ord.TriggerMcapUsdc*0.9999
			case "STOP_LOSS":
				triggered = l.MarketCapUsdc <= ord.TriggerMcapUsdc*1.0001
			}
			if !triggered {
				continue
			}

			// Claim order atomically to avoid double-execution across concurrent ticks.
			res, err := e.db.Exec(`UPDATE limit_orders SET status='EXECUTING', updated_at=? WHERE id=? AND status='OPEN'`,
				time.Now().UnixMilli(), ord.ID)
			if err != nil {
				continue
			}
			if n, _ := res.RowsAffected(); n == 0 {
				continue
			}

			var tradeReq TradeRequestInput
			if ord.OrderType == "LIMIT_BUY" {
				tradeReq = TradeRequestInput{
					TraderAddress:    ord.TraderAddress,
					Side:             "BUY",
					Amount:           ord.AmountUsdc,
					MaxSlippageBps:   500,
					CallerTelegramID: ord.TelegramID,
				}
			} else {
				var bal float64
				_ = e.db.QueryRow(`SELECT balance FROM holders WHERE launch_id=? AND LOWER(address)=LOWER(?) LIMIT 1`,
					launchID, ord.TraderAddress).Scan(&bal)
				sellAmt := bal * (ord.SellPct / 100.0)
				if sellAmt <= 1e-6 {
					_, _ = e.db.Exec(`UPDATE limit_orders SET status='FAILED', error_msg='no token balance', updated_at=? WHERE id=?`,
						time.Now().UnixMilli(), ord.ID)
					continue
				}
				tradeReq = TradeRequestInput{
					TraderAddress:    ord.TraderAddress,
					Side:             "SELL",
					Amount:           sellAmt,
					MaxSlippageBps:   500,
					CallerTelegramID: ord.TelegramID,
				}
			}

			trade, updated, execErr := e.executeTradeCore(launchID, tradeReq, false)
			now := time.Now().UnixMilli()
			if execErr != nil {
				_, _ = e.db.Exec(`UPDATE limit_orders SET status='FAILED', error_msg=?, updated_at=? WHERE id=?`,
					execErr.Error(), now, ord.ID)
				e.hub.Publish("ORDER_FAILED", map[string]any{
					"orderId": ord.ID, "telegramId": ord.TelegramID, "traderAddress": ord.TraderAddress,
					"launchId": launchID, "symbol": l.Symbol, "orderType": ord.OrderType, "error": execErr.Error(),
				})
				continue
			}

			_, _ = e.db.Exec(`UPDATE limit_orders SET status='FILLED', tx_hash=?, filled_price_usdc=?, updated_at=? WHERE id=?`,
				trade.TxHash, trade.PriceUsdc, now, ord.ID)
			e.hub.Publish("ORDER_FILLED", map[string]any{
				"orderId": ord.ID, "telegramId": ord.TelegramID, "traderAddress": ord.TraderAddress,
				"launchId": launchID, "symbol": l.Symbol, "orderType": ord.OrderType,
				"side": trade.Side, "usdcAmount": trade.UsdcAmount, "tokenAmount": trade.TokenAmount,
				"priceUsdc": trade.PriceUsdc, "marketCapUsdc": updated.MarketCapUsdc, "txHash": trade.TxHash,
			})
			l = &updated.LaunchToken
		}
	}

	e.evaluateAlertsForLaunch(l)
}

func (e *Engine) CreatePriceAlert(telegramID int64, launchID, direction string, targetMcap float64) (*PriceAlert, error) {
	if targetMcap <= 0 || math.IsNaN(targetMcap) || math.IsInf(targetMcap, 0) {
		return nil, errors.New("positive targetMcapUsdc required")
	}
	direction = strings.ToUpper(strings.TrimSpace(direction))
	l, err := e.getLaunch(launchID)
	if err != nil || l == nil {
		return nil, errors.New("launch not found")
	}
	if direction != "ABOVE" && direction != "BELOW" {
		if targetMcap >= l.MarketCapUsdc {
			direction = "ABOVE"
		} else {
			direction = "BELOW"
		}
	}
	now := time.Now().UnixMilli()
	al := &PriceAlert{
		ID:             uid("alr"),
		TelegramID:     telegramID,
		LaunchID:       l.ID,
		Symbol:         l.Symbol,
		Direction:      direction,
		TargetMcapUsdc: targetMcap,
		Active:         true,
		CreatedAt:      now,
	}
	_, err = e.db.Exec(`INSERT INTO price_alerts (id, telegram_id, launch_id, direction, target_mcap_usdc, active, created_at)
		VALUES (?, ?, ?, ?, ?, 1, ?)`, al.ID, al.TelegramID, al.LaunchID, al.Direction, al.TargetMcapUsdc, now)
	if err != nil {
		return nil, err
	}
	return al, nil
}

func (e *Engine) ListPriceAlerts(telegramID int64) ([]PriceAlert, error) {
	rows, err := e.db.Query(`
		SELECT a.id, a.telegram_id, a.launch_id, COALESCE(l.symbol, ''), a.direction, a.target_mcap_usdc, a.active, a.created_at
		FROM price_alerts a
		LEFT JOIN launches l ON l.id = a.launch_id
		WHERE a.telegram_id=? AND a.active=1
		ORDER BY a.created_at DESC LIMIT 30`, telegramID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PriceAlert
	for rows.Next() {
		var a PriceAlert
		var act int
		if rows.Scan(&a.ID, &a.TelegramID, &a.LaunchID, &a.Symbol, &a.Direction, &a.TargetMcapUsdc, &act, &a.CreatedAt) == nil {
			a.Active = act != 0
			out = append(out, a)
		}
	}
	return out, nil
}

func (e *Engine) DeletePriceAlert(id string, telegramID int64) error {
	_, err := e.db.Exec(`UPDATE price_alerts SET active=0 WHERE id=? AND telegram_id=?`, id, telegramID)
	return err
}

func (e *Engine) evaluateAlertsForLaunch(l *LaunchToken) {
	rows, err := e.db.Query(`SELECT id, telegram_id, direction, target_mcap_usdc FROM price_alerts WHERE launch_id=? AND active=1`, l.ID)
	if err != nil {
		return
	}
	type item struct {
		id     string
		tgID   int64
		dir    string
		target float64
	}
	var list []item
	for rows.Next() {
		var it item
		if rows.Scan(&it.id, &it.tgID, &it.dir, &it.target) == nil {
			list = append(list, it)
		}
	}
	_ = rows.Close()

	for _, it := range list {
		hit := (it.dir == "ABOVE" && l.MarketCapUsdc >= it.target) ||
			(it.dir == "BELOW" && l.MarketCapUsdc <= it.target)
		if !hit {
			continue
		}
		res, err := e.db.Exec(`UPDATE price_alerts SET active=0 WHERE id=? AND active=1`, it.id)
		if err != nil {
			continue
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		e.hub.Publish("PRICE_ALERT_TRIGGERED", map[string]any{
			"alertId":        it.id,
			"telegramId":     it.tgID,
			"launchId":       l.ID,
			"symbol":         l.Symbol,
			"direction":      it.dir,
			"targetMcapUsdc": it.target,
			"marketCapUsdc":  l.MarketCapUsdc,
			"priceUsdc":      l.PriceUsdc,
			"summary":        fmt.Sprintf("$%s reached MCap $%.0f", l.Symbol, l.MarketCapUsdc),
		})
	}
}
