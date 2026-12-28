package strategy

import "slices"

// 卖点：只看当天有没有满足平仓规则，不管手里有没有单子、是哪天买的，只用来展示，不参与回测。
// 只包含不看买入价和买入日的规则：转熊（转牛）、连续 3 天跌破（站上）EMA40、EMA5 与 EMA20 交叉。
// 止损、反弹 3 倍 ATR、盈利后的形态、超跌类单子到中轨或上轨，都要有具体的一笔单子才能判断，不在这里

// ClosePoint 某天收盘满足了平仓规则
type ClosePoint struct {
	Index  int
	Signal Signal // sell 平多，cover 平空
}

// ClosePointer 能脱离持仓判断卖点的策略实现此接口
type ClosePointer interface {
	// ClosePoint 第 i 根K线收盘是否刚满足平多（short 为 true 时平空）的规则
	ClosePoint(i int, short bool) Signal
}

// ClosePoints 从第 from 根K线起，一本账所做方向的卖点；已经真正平仓的那天不重复列出
func ClosePoints(ev Evaluator, b Book, candles []Candle, from int) []ClosePoint {
	p, ok := ev.(ClosePointer)
	if !ok {
		return nil
	}
	ready, _ := ev.(ReadyChecker)
	type key struct {
		time   int64
		action Action
	}
	closed := map[key]bool{}
	for _, t := range b.Result.Trades {
		closed[key{t.SignalTime, t.Action}] = true
	}
	for _, x := range b.Result.Pending {
		closed[key{x.SignalTime, x.Action}] = true
	}
	var out []ClosePoint
	for i := max(from, 1); i < len(candles); i++ {
		if ready != nil && !ready.Ready(i) {
			continue
		}
		for _, short := range []bool{false, true} {
			if short && b.Direction == DirectionLong || !short && b.Direction == DirectionShort {
				continue
			}
			if sig := p.ClosePoint(i, short); sig.Action != ActionNone && !closed[key{candles[i].Time, sig.Action}] {
				out = append(out, ClosePoint{i, sig})
			}
		}
	}
	return out
}

// ClosePoint 牛市里只看牛市单的规则，熊市里只看熊市空单的规则，震荡市里两类规则都看，因为单子可能是上一阶段留下的。
// 连续多天满足时只算第一天；筛选了阶段或单子类型时，只看对应单子的规则
func (e *autoRegimeEval) ClosePoint(i int, short bool) Signal {
	m, trend, against := e.ind.Classify(i), MarketBull, MarketBear
	if short {
		trend, against = against, trend
	}
	if m == against {
		if e.ind.Classify(i-1) == against {
			return Signal{}
		}
		return e.Exit(i, &Position{Short: short})
	}
	if e.watches(trend, short) {
		if sig := e.trendClose(i, short); sig.Action != ActionNone && e.trendClose(i-1, short).Action == ActionNone {
			return withRegime(sig, m)
		}
	}
	if r, ok := e.subs[MarketRange].(*rangeEMAMACDEval); ok && m == MarketRange && e.watches(MarketRange, short) {
		if short {
			return withRegime(r.exitShort(i), m)
		}
		return withRegime(r.crossDown(i), m)
	}
	return Signal{}
}

// trendClose 牛市单、熊市空单按 EMA40 平仓的规则
func (e *autoRegimeEval) trendClose(i int, short bool) Signal {
	if short {
		if s, ok := e.subs[MarketBear].(*bearTrendEval); ok {
			return s.emaExit(i)
		}
	} else if s, ok := e.subs[MarketBull].(*bullTrendEval); ok {
		return s.Exit(i, nil)
	}
	return Signal{}
}

// watches 按当前的筛选，是否会做 m 阶段用均线平仓的那类单子
func (e *autoRegimeEval) watches(m Market, short bool) bool {
	code := ReasonBullTrendEntry
	switch {
	case m == MarketRange && short:
		code = ReasonRangeShortCross
	case m == MarketRange:
		code = ReasonRangeEMACrossUp
	case short:
		code = ReasonBearTrendEntry
	}
	return (e.only == "" || e.only == m) && (len(e.codes) == 0 || slices.Contains(e.codes, code))
}
