package strategy

import (
	"fmt"
	"slices"
)

// AutoRegime 自适应策略：每天收盘先判断市场阶段（见 regime.go），再按阶段分派给对应策略
//
//   - 牛市阶段：用牛市策略 BullTrend 买入
//   - 震荡市阶段：用震荡市策略 RangeEMAMACD 买入或开空
//   - 熊市阶段：用熊市策略 BearTrend 开空
//
// 转入熊市时清掉多单，转入牛市时清掉空单。
//
// 空单不论由哪个策略开出，收盘浮盈 10% 以上时出现看涨吞没就平仓，之后 10 天不开空。
//
// 其余情况下，持仓由开仓的策略负责平仓，阶段切换不会换卖出规则，否则刚买入的仓位可能因为阶段变化而套用不匹配的规则。
type AutoRegime struct{}

// ReasonRegimeBear 转入熊市阶段清仓
const ReasonRegimeBear ReasonCode = "regime_bear"

// ReasonRegimeBull 转入牛市阶段平掉空单
const ReasonRegimeBull ReasonCode = "regime_bull"

// ReasonShortEngulf 空单盈利后出现看涨吞没平仓
const ReasonShortEngulf ReasonCode = "short_engulf_cover"

const (
	// 空单收盘浮盈达到该比例后才看形态：刚开空就出现的看涨吞没多是下跌途中的小反弹。5%～20% 在 2018～2022 和 2023 年以后都比不看形态好
	shortEngulfGain = 0.1
	// 形态平仓后暂停开空的天数，从信号当天算起：熊市开空条件很宽，不停的话次日就会重新开空，常撞上反弹而止损。8～20 天在两段数据上都比不看形态好
	shortEngulfPause = 10
)

// autoRegimeSubs 各阶段使用的策略，修改分派关系只需改这里
var autoRegimeSubs = map[Market]Strategy{
	MarketBull:  BullTrend{},
	MarketRange: RangeEMAMACD{},
	MarketBear:  BearTrend{},
}

func (AutoRegime) Info() Info {
	labels := map[ReasonCode]string{ReasonRegimeBear: "转入熊市清仓", ReasonRegimeBull: "转入牛市平空", ReasonShortEngulf: "看涨吞没平空"}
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
	for _, code := range []ReasonCode{ReasonBearTrendEntry, ReasonRangeShortCross} {
		t := entryTypes[code]
		t.Why += fmt.Sprintf("；赚到 %.0f%% 后出现看涨吞没，也先平仓", shortEngulfGain*100)
		entryTypes[code] = t
	}
	return Info{
		ID:          "auto_regime",
		Name:        "市场阶段自适应",
		Market:      MarketAuto,
		MarketLabel: MarketLabels[MarketAuto],
		Description: "每天先判断牛市、熊市、震荡市，再用对应阶段的策略：牛市用趋势持有，震荡市用 EMA趋势 + RSI超跌（做空只做趋势单），熊市趋势做空；空单赚到 10% 后出现看涨吞没就平仓，并暂停开空 10 天",
		Notes: []string{
			"阶段判断：牛市 EMA20 > EMA60 > EMA120、ADX >= 25 且 10 天内创过 60 日收盘新高；熊市 EMA20 < EMA60、ADX >= 25 且 10 天内创过 60 日收盘新低；其余为震荡市",
			"熊市不要求 EMA60 < EMA120：暴涨后 EMA120 远低于 EMA60，大跌时要几个月才能排成空头，会把暴跌误判为震荡市",
			"开仓说明里的压力位、认错位、盈亏比按信号当天收盘价估算，只供参考，不影响买卖：回测里按空间或盈亏比筛选单子，收益反而变差。牛市单、趋势单和两种空单没有目标价，用前 60 天的最高价或最低价作参考",
			"所有指标都算出有效值之前不买入（数据从 2017-08-17 开始，约到 2018-01-02 才齐），避免用残缺的指标交易",
			"均线和 ADX 都滞后，急跌之后即使已横盘反弹也会长期维持空头排列，所以牛熊还要求价格仍在创新高/新低",
			"ATR 占比、布林带宽度只记录供分析，目前不参与阶段判断",
			"持仓由开仓的策略负责平仓，阶段切换不换平仓规则；转入熊市阶段时清掉多单，转入牛市阶段时清掉空单",
			"空单规则由多单规则反向而来，参数相同；熊市空单另加了反弹 3 倍 ATR 平仓，因为熊市反弹急，只等站回 EMA40 会吐回大部分浮盈",
			"空单赚到 10% 后出现看涨吞没就平仓，之后 10 天不开空：不停这几天的话，熊市里次日又会开空，常撞上反弹而止损。没有用长下影，它在熊市里常常只是下跌途中停一下，效果不稳定。历史上只触发 12 次，而且是比较多种组合后选出来的，以后的提升多半没有回测里那么大",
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
		Setups:     AutoRegime{}.Rules(Params{}).Groups,
	}
}

func (AutoRegime) Rules(p Params) Rules {
	r := Rules{
		Indicators: fmt.Sprintf("EMA、ADX(14)、ATR(14)、慢速 MACD(%d,%d,%d)、KDJ(9,3,3)、RSI(%d)、布林带(%d,%.0f)", rangeMACDFast, rangeMACDSlow, rangeMACDSignal, rangeRSIPeriod, rangeBBPeriod, rangeBBMult),
		StopLoss:   StopRule(p.StopRate),
		Execution:  ExecutionRule(p),
	}
	common := []CommonRule{
		{DirectionBoth, "阶段只决定开哪类单，不决定怎么平：阶段变了，仍按开仓时那类单子的规则平仓"},
		{DirectionLong, "转入熊市时，清掉手里的多单"},
		{DirectionShort, "转入牛市时，平掉手里的空单"},
		{DirectionShort, fmt.Sprintf("空单因看涨吞没平仓后，%d 天内不再开空", shortEngulfPause)},
	}
	for _, m := range []Market{MarketBull, MarketRange, MarketBear} {
		if p.EntryMarket != "" && p.EntryMarket != m {
			continue // 只看一个阶段时，只列出该阶段会开的单子
		}
		sub := autoRegimeSubs[m].Rules(p)
		longs := 0
		for _, g := range sub.Groups {
			if len(p.EntryCodes) > 0 {
				g.Setups = slices.DeleteFunc(g.Setups, func(s Setup) bool { return !slices.Contains(p.EntryCodes, s.Code) })
				if len(g.Setups) == 0 {
					continue
				}
			}
			for i := range g.Setups {
				if g.Setups[i].Side == DirectionLong {
					longs++
				} else {
					g.Setups[i].Exit = append(g.Setups[i].Exit, fmt.Sprintf("赚到 %.0f%% 后，出现看涨吞没", shortEngulfGain*100))
				}
			}
			r.Groups = append(r.Groups, g)
		}
		if longs > 1 { // 只开一类多单时，不存在同一天选哪类的问题
			common = append(common, sub.Common...)
		}
	}
	for _, c := range common {
		if c.Side == DirectionBoth || r.Has(c.Side) {
			r.Common = append(r.Common, c)
		}
	}
	return r
}

func (AutoRegime) Prepare(candles []Candle, p Params) Evaluator {
	subs := make(map[Market]Evaluator, len(autoRegimeSubs))
	for m, s := range autoRegimeSubs {
		subs[m] = s.Prepare(candles, p)
	}
	return &autoRegimeEval{c: candles, ind: CalcRegimeIndicators(candles), subs: subs, only: p.EntryMarket, codes: p.EntryCodes}
}

type autoRegimeEval struct {
	c     []Candle
	ind   RegimeIndicators
	subs  map[Market]Evaluator
	only  Market       // 只在该阶段开仓，空值为不限
	codes []ReasonCode // 只开这几类单子，空为不限
	// shortFrom 从第几根K线起可以开空，看涨吞没平仓后推迟；回测按时间顺序逐根调用，每次回测都重新 Prepare
	shortFrom int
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
	return withRegime(e.pick(sub.Entry(i)), m)
}

// pick 只保留所选那几类单子的开仓信号。同一天满足多类时，只算排在最前的那一类，与不筛选时的归类一致
func (e *autoRegimeEval) pick(sig Signal) Signal {
	if len(e.codes) > 0 && !slices.Contains(e.codes, sig.Code) {
		return Signal{}
	}
	return sig
}

// EntryShort 由所处阶段的策略给出开空信号
func (e *autoRegimeEval) EntryShort(i int) Signal {
	if i < e.shortFrom {
		return Signal{}
	}
	m, entry := e.entrySub(i)
	if sub, ok := entry.(ShortEvaluator); ok {
		return withRegime(e.pick(sub.EntryShort(i)), m)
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
	owner := e.ind.Classify(pos.signalIndex())
	sub, ok := e.subs[owner]
	if !ok {
		return Signal{}
	}
	if sig := sub.Exit(i, pos); sig.Action != ActionNone || !pos.Short {
		return withRegime(sig, m)
	}
	return withRegime(e.engulfCover(i, pos), m)
}

// engulfCover 空单收盘浮盈达标后出现看涨吞没时平仓，并暂停开空；成交当天刚开仓，从第二天起才看
func (e *autoRegimeEval) engulfCover(i int, pos *Position) Signal {
	gain := 1 - e.c[i].Close/pos.EntryPrice
	if i <= pos.EntryIndex || gain < shortEngulfGain || !engulfing(e.c, i, true) {
		return Signal{}
	}
	e.shortFrom = i + shortEngulfPause
	return Signal{ActionCover, ReasonShortEngulf, fmt.Sprintf(
		"收盘 %.2f 比开空价 %.2f 低 %.1f%%，出现看涨吞没；之后 %d 天不开空", e.c[i].Close, pos.EntryPrice, gain*100, shortEngulfPause)}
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
	if sub, ok := e.subs[e.ind.Classify(pos.signalIndex())].(StopUpdater); ok {
		sub.UpdateStops(i, pos)
	}
}

// EntryLevels 由开仓的策略给出
func (e *autoRegimeEval) EntryLevels(i int, code ReasonCode) (EntryLevels, bool) {
	if sub, ok := e.subs[e.ind.Classify(i)].(Planner); ok {
		return sub.EntryLevels(i, code)
	}
	return EntryLevels{}, false
}
