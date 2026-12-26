package strategy

import "fmt"

// AutoRegime 自适应策略：每天收盘先判断市场阶段（见 regime.go），再按阶段分派给对应策略
//
//   - 牛市阶段：用牛市策略 BullTrend 买入
//   - 震荡市阶段：用震荡市策略 RangeEMAMACD 买入或开空
//   - 熊市阶段：用熊市策略 BearTrend 开空
//
// 转入熊市时清掉多单，转入牛市时清掉空单。
//
// 持仓由开仓的策略负责平仓，阶段切换不会换卖出规则，否则刚买入的仓位可能因为阶段变化而套用不匹配的规则。
type AutoRegime struct{}

// ReasonRegimeBear 转入熊市阶段清仓
const ReasonRegimeBear ReasonCode = "regime_bear"

// ReasonRegimeBull 转入牛市阶段平掉空单
const ReasonRegimeBull ReasonCode = "regime_bull"

// autoRegimeSubs 各阶段使用的策略，修改分派关系只需改这里
var autoRegimeSubs = map[Market]Strategy{
	MarketBull:  BullTrend{},
	MarketRange: RangeEMAMACD{},
	MarketBear:  BearTrend{},
}

func (AutoRegime) Info() Info {
	labels := map[ReasonCode]string{ReasonRegimeBear: "转入熊市清仓", ReasonRegimeBull: "转入牛市平空"}
	entryTypes := map[ReasonCode]EntryType{}
	warmup := regimeEMASlow
	for _, s := range autoRegimeSubs {
		info := s.Info()
		for code, label := range info.ReasonLabels {
			labels[code] = label
		}
		for code, t := range info.EntryTypes {
			entryTypes[code] = t
		}
		if info.WarmupBars > warmup {
			warmup = info.WarmupBars
		}
	}
	return Info{
		ID:          "auto_regime",
		Name:        "市场阶段自适应",
		Market:      MarketAuto,
		MarketLabel: MarketLabels[MarketAuto],
		Description: "每天先判断牛市、熊市、震荡市，再用对应阶段的策略：牛市用趋势持有，震荡市用 EMA趋势 + RSI超跌（做空只做趋势单），熊市趋势做空",
		Notes: []string{
			"阶段判断：牛市 EMA20 > EMA60 > EMA120、ADX >= 25 且 10 天内创过 60 日收盘新高；熊市 EMA20 < EMA60、ADX >= 25 且 10 天内创过 60 日收盘新低；其余为震荡市",
			"熊市不要求 EMA60 < EMA120：暴涨后 EMA120 远低于 EMA60，大跌时要几个月才能排成空头，会把暴跌误判为震荡市",
			"所有指标都算出有效值之前不买入（数据从 2017-08-17 开始，约到 2018-01-02 才齐），避免用残缺的指标交易",
			"均线和 ADX 都滞后，急跌之后即使已横盘反弹也会长期维持空头排列，所以牛熊还要求价格仍在创新高/新低",
			"ATR 占比、布林带宽度只记录供分析，目前不参与阶段判断",
			"持仓由开仓的策略负责平仓，阶段切换不换平仓规则；转入熊市阶段时清掉多单，转入牛市阶段时清掉空单",
			"空单规则由多单规则反向而来，参数相同；熊市空单另加了反弹 3 倍 ATR 平仓，因为熊市反弹急，只等站回 EMA40 会吐回大部分浮盈",
		},
		Options:      []OptionInfo{},
		ReasonLabels: labels,
		EntryTypes:   entryTypes,
		Indicators: []IndicatorInfo{
			{"close", "收盘"}, {"ema20", "EMA20"}, {"ema40", "EMA40"}, {"ema60", "EMA60"}, {"ema120", "EMA120"},
			{"adx", "ADX"}, {"bars_since_high", "距60日新高天数"}, {"bars_since_low", "距60日新低天数"},
			{"plus_di", "+DI"}, {"minus_di", "-DI"}, {"atr_pct", "ATR占比"}, {"bb_width", "布林带宽度"},
			{"ema5", "EMA5"}, {"delta_slow", "慢速MACD柱(48,104,36)"}, {"k", "K"}, {"d", "D"}, {"rsi", "RSI"},
		},
		WarmupBars: warmup,
		Directions: []Direction{DirectionLong, DirectionShort},
	}
}

func (AutoRegime) Rules(p Params) Rules {
	bull, rng, bear := autoRegimeSubs[MarketBull].Rules(p), autoRegimeSubs[MarketRange].Rules(p), autoRegimeSubs[MarketBear].Rules(p)
	r := Rules{
		Indicators: fmt.Sprintf("阶段判断：EMA20、EMA60、EMA120、ADX(14)，牛熊需 ADX >= %.0f 且 %d 天内创过 %d 日收盘新高/新低。牛市策略：%s。震荡市策略：%s", regimeADXTrend, regimeFreshBars, regimeExtremeBars, bull.Indicators, rng.Indicators),
		Buy:        fmt.Sprintf("牛市阶段 — %s。震荡市阶段 — %s。熊市阶段不买入", bull.Buy, rng.Buy),
		Sell:       fmt.Sprintf("转入熊市阶段时清仓；否则由买入它的策略卖出。牛市策略买入的仓位 — %s。震荡市策略买入的仓位 — %s", bull.Sell, rng.Sell),
		Short:      fmt.Sprintf("熊市阶段 — %s。震荡市阶段 — %s。牛市阶段不开空", bear.Short, rng.Short),
		Cover:      fmt.Sprintf("转入牛市阶段时平仓；否则由开仓的策略平仓。熊市策略开的空单 — %s。震荡市策略开的空单 — %s", bear.Cover, rng.Cover),
		StopLoss:   StopRule(p.StopRate),
		Execution:  ExecutionRule(p),
	}
	// 只看一个阶段时，只列出该阶段会用到的规则
	switch p.EntryMarket {
	case MarketBull:
		r.Buy = fmt.Sprintf("只在牛市阶段 — %s", bull.Buy)
		r.Sell = fmt.Sprintf("转入熊市阶段时清仓；否则%s", bull.Sell)
		r.Short, r.Cover = "", ""
	case MarketRange:
		r.Buy = fmt.Sprintf("只在震荡市阶段 — %s", rng.Buy)
		r.Sell = fmt.Sprintf("转入熊市阶段时清仓；否则%s", rng.Sell)
		r.Short = fmt.Sprintf("只在震荡市阶段 — %s", rng.Short)
		r.Cover = fmt.Sprintf("转入牛市阶段时平仓；否则%s", rng.Cover)
	case MarketBear:
		r.Buy, r.Sell = "", ""
		r.Short = fmt.Sprintf("只在熊市阶段 — %s", bear.Short)
		r.Cover = fmt.Sprintf("转入牛市阶段时平仓；否则%s", bear.Cover)
	}
	return r
}

func (AutoRegime) Prepare(candles []Candle, p Params) Evaluator {
	subs := make(map[Market]Evaluator, len(autoRegimeSubs))
	for m, s := range autoRegimeSubs {
		subs[m] = s.Prepare(candles, p)
	}
	return &autoRegimeEval{c: candles, ind: CalcRegimeIndicators(candles), subs: subs, only: p.EntryMarket}
}

type autoRegimeEval struct {
	c    []Candle
	ind  RegimeIndicators
	subs map[Market]Evaluator
	only Market // 只在该阶段开仓，空值为不限
}

// entrySub 第 i 根K线所处阶段及负责开仓的策略，该阶段不开仓时为 nil
func (e *autoRegimeEval) entrySub(i int) (Market, Evaluator) {
	m := e.ind.Classify(i)
	if e.only != "" && m != e.only {
		return m, nil
	}
	return m, e.subs[m]
}

func (e *autoRegimeEval) Snapshot(i int) map[string]float64 {
	ind := e.ind
	m := snapshot(e.c[i], i, map[string][]float64{
		"ema20": ind.EMAFast, "ema60": ind.EMAMid, "ema120": ind.EMASlow,
		"adx": ind.ADX, "bars_since_high": ind.BarsSinceHigh, "bars_since_low": ind.BarsSinceLow,
		"plus_di": ind.PlusDI, "minus_di": ind.MinusDI, "atr_pct": ind.ATRPct, "bb_width": ind.BBWidth,
	})
	// 牛市策略的指标除卖出用的 EMA40 外，都已包含在阶段指标里
	if v, ok := e.subs[MarketBull].Snapshot(i)["ema40"]; ok {
		m["ema40"] = v
	}
	// 补充震荡市策略的指标
	sub := e.subs[MarketRange].Snapshot(i)
	for from, to := range map[string]string{"ema5": "ema5", "delta": "delta_slow", "k": "k", "d": "d", "rsi": "rsi"} {
		if v, ok := sub[from]; ok {
			m[to] = v
		}
	}
	return m
}

// withRegime 在信号说明前标注所处阶段
func withRegime(sig Signal, m Market) Signal {
	if sig.Action != ActionNone {
		sig.Reason = fmt.Sprintf("[%s阶段] %s", MarketLabels[m], sig.Reason)
	}
	return sig
}

func (e *autoRegimeEval) Entry(i int) Signal {
	m, sub := e.entrySub(i)
	if sub == nil {
		return Signal{}
	}
	return withRegime(sub.Entry(i), m)
}

// EntryShort 由所处阶段的策略给出开空信号
func (e *autoRegimeEval) EntryShort(i int) Signal {
	m, entry := e.entrySub(i)
	if sub, ok := entry.(ShortEvaluator); ok {
		return withRegime(sub.EntryShort(i), m)
	}
	return Signal{}
}

func (e *autoRegimeEval) Exit(i int, pos *Position) Signal {
	m := e.ind.Classify(i)
	ind := e.ind
	if m == MarketBull && pos.Short {
		return Signal{ActionCover, ReasonRegimeBull, fmt.Sprintf(
			"[牛市阶段] 转入牛市平空：EMA20(%.2f) > EMA60(%.2f) > EMA120(%.2f)，ADX %.1f >= %.0f，%.0f 天前创 %d 日新高",
			ind.EMAFast[i], ind.EMAMid[i], ind.EMASlow[i], ind.ADX[i], regimeADXTrend, ind.BarsSinceHigh[i], regimeExtremeBars)}
	}
	if m == MarketBear && !pos.Short {
		return Signal{ActionSell, ReasonRegimeBear, fmt.Sprintf(
			"[熊市阶段] 转入熊市清仓：EMA20(%.2f) < EMA60(%.2f)，ADX %.1f >= %.0f，%.0f 天前创 %d 日新低",
			ind.EMAFast[i], ind.EMAMid[i], ind.ADX[i], regimeADXTrend, ind.BarsSinceLow[i], regimeExtremeBars)}
	}
	// 开仓信号在成交前一根K线收盘产生，此时的阶段决定了由哪个策略负责这笔持仓
	owner := e.ind.Classify(pos.EntryIndex - 1)
	sub, ok := e.subs[owner]
	if !ok {
		return Signal{}
	}
	return withRegime(sub.Exit(i, pos), m)
}

// Ready 市场阶段和各阶段策略的指标都算出有效值后才开仓
func (e *autoRegimeEval) Ready(i int) bool {
	if e.ind.Classify(i) == MarketUnknown {
		return false
	}
	for _, sub := range e.subs {
		if r, ok := sub.(ReadyChecker); ok && !r.Ready(i) {
			return false
		}
	}
	return true
}

// UpdateStops 止损单由买入这笔持仓的策略负责
func (e *autoRegimeEval) UpdateStops(i int, pos *Position) {
	if sub, ok := e.subs[e.ind.Classify(pos.EntryIndex-1)].(StopUpdater); ok {
		sub.UpdateStops(i, pos)
	}
}
