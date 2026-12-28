package strategy

import (
	"fmt"

	"github.com/TangSengDaoDao/TangSengDaoDaoServer/modules/trade/indicator"
)

// BearTrend 熊市趋势做空：由 BullTrend 反向而来，只做空
//
// 开空（空仓时）：市场阶段为熊市（见 regime.go）且收盘 < EMA20，且 EMA20 比 EMA60 低不到 6%（跌远了不追空）
//
// 平空（持有空单时，满足任一条，次日开盘平仓）：
//   - 反弹离场：收盘比持仓以来的最低收盘高出 3 倍 ATR(14)
//   - 兜底：连续 3 天收盘高于 EMA40（与 BullTrend 的卖出相反）
//
// 熊市跌得急、反弹也急，只等价格站回 EMA40 会把大部分浮盈吐回去，所以比多单多一条反弹离场
type BearTrend struct{}

const (
	ReasonBearTrendEntry   ReasonCode = "bear_trend_entry"   // 熊市阶段跌破EMA20
	ReasonBearTrendExit    ReasonCode = "bear_trend_exit"    // 连续3天高于EMA40
	ReasonBearTrendRebound ReasonCode = "bear_trend_rebound" // 从最低收盘反弹3倍ATR
)

// bearTrendReboundATR 反弹离场的 ATR 倍数。BTC 上 2.5～3.5 倍的结果接近：2018～2022 年明显好于只用 EMA40，
// 2023 年以后基本持平；4 倍以上几乎不起作用
const bearTrendReboundATR = 3.0

// bearTrendMaxGap EMA20 比 EMA60 低这么多以上时不开空：均线差得远说明已经跌了很久，这时追空常撞上反弹。
// 用 12 种日线收盘时间检验，门槛在 4%～13% 之间多数都比不过滤好（只看 8 点收盘的日线时略差），另外 6 个币也略好；好处主要来自 2018～2022 年
const bearTrendMaxGap = 0.06

func (BearTrend) Info() Info {
	return Info{
		ID:          "bear_trend",
		Name:        "熊市趋势做空",
		Market:      MarketBear,
		MarketLabel: MarketLabels[MarketBear],
		Description: "熊市阶段跌破 EMA20 开空（EMA20 比 EMA60 低 6% 以上时不追），从最低收盘反弹 3 倍 ATR，或连续 3 天收盘高于 EMA40 时平仓",
		Notes: []string{
			"开仓规则和 EMA40 平仓规则是牛市趋势持有的反向，参数相同",
			"反弹离场是为做空单独加的：原来只等连续 3 天收盘高于 EMA40，熊市空单平均最高浮盈 23.9%，最后只留下约 4%；加上后 2018～2022 年明显变好，2023 年以后基本持平。历史收益的提升有一部分来自平得早、赶上了随后的多单",
			"EMA20 比 EMA60 低 6% 以上时不开空：跌远了再追空，胜率明显偏低。换成其他日线收盘时间检验，大多变好；北京时间 8 点收盘的回测收益反而略降",
			"空单按 1 倍、不加杠杆计算，按永续合约计资金费，费率为固定值，实际每 8 小时变动、可能付也可能收；价格数据为现货，与合约价格略有差异",
		},
		Options: []OptionInfo{},
		ReasonLabels: map[ReasonCode]string{
			ReasonBearTrendEntry:   "熊市阶段跌破EMA20",
			ReasonBearTrendExit:    "连续3天高于EMA40",
			ReasonBearTrendRebound: "反弹3倍ATR平空",
		},
		EntryTypes: map[ReasonCode]EntryType{
			ReasonBearTrendEntry: {"熊市空单", "市场处于熊市阶段，价格在均线下方且近期创过新低，但还没有跌得太远。做空是为了拿住整段下跌，从最低收盘反弹 3 倍 ATR（约 3 天的平均波动），或连续 3 天收盘高于 EMA40 就平仓"},
		},
		Indicators: []IndicatorInfo{
			{"close", "收盘"}, {"ema20", "EMA20"}, {"ema40", "EMA40"}, {"ema60", "EMA60"},
			{"adx", "ADX"}, {"atr_pct", "ATR占比"}, {"bars_since_low", "距60日新低天数"},
		},
		WarmupBars: regimeEMASlow + regimeDMIPeriod,
		Directions: []Direction{DirectionShort},
	}
}

func (BearTrend) Rules(p Params) Rules {
	return Rules{
		Groups: []RuleGroup{ruleGroup(MarketBear, Setup{
			Code: ReasonBearTrendEntry, Side: DirectionShort, Label: "熊市空单",
			Entry: []string{
				fmt.Sprintf("收盘 < EMA%d", regimeEMAFast),
				fmt.Sprintf("EMA%d 比 EMA%d 低不到 %.0f%%（跌远了不追空）", regimeEMAFast, regimeEMAMid, bearTrendMaxGap*100),
			},
			Exit: []string{
				fmt.Sprintf("收盘比持仓以来的最低收盘高出 %.0f 倍 ATR", bearTrendReboundATR),
				fmt.Sprintf("连续 %d 天收盘 > EMA%d", bullTrendExitDays, bullTrendExitEMA),
			},
		})},
		Indicators: "EMA、ADX(14)、ATR(14)",
		StopLoss:   StopRule(p.StopRate),
		Execution:  ExecutionRule(p),
	}
}

func (BearTrend) Prepare(candles []Candle, _ Params) Evaluator {
	closes := make([]float64, len(candles))
	for i, c := range candles {
		closes[i] = c.Close
	}
	return &bearTrendEval{c: candles, ind: CalcRegimeIndicators(candles), exitEMA: indicator.PineEMA(closes, bullTrendExitEMA)}
}

type bearTrendEval struct {
	c       []Candle
	ind     RegimeIndicators
	exitEMA []float64 // 平仓用的 EMA40
}

func (e *bearTrendEval) Snapshot(i int) map[string]float64 {
	ind := e.ind
	return snapshot(e.c[i], i, map[string][]float64{
		"ema20": ind.EMAFast, "ema40": e.exitEMA, "ema60": ind.EMAMid, "adx": ind.ADX, "atr_pct": ind.ATRPct, "bars_since_low": ind.BarsSinceLow,
	})
}

// Ready 市场阶段可判断时指标都已有效
func (e *bearTrendEval) Ready(i int) bool {
	return e.ind.Classify(i) != MarketUnknown
}

// Entry 只做空，不买入
func (e *bearTrendEval) Entry(int) Signal { return Signal{} }

func (e *bearTrendEval) EntryShort(i int) Signal {
	close, ema20, ema60 := e.c[i].Close, e.ind.EMAFast[i], e.ind.EMAMid[i]
	if gap := 1 - ema20/ema60; e.ind.Classify(i) == MarketBear && close < ema20 && gap < bearTrendMaxGap {
		return Signal{ActionShort, ReasonBearTrendEntry, fmt.Sprintf(
			"熊市阶段，收盘 %.2f < EMA20(%.2f)，EMA20 比 EMA60(%.2f) 低 %.1f%%，不到 %.0f%%", close, ema20, ema60, gap*100, bearTrendMaxGap*100)}
	}
	return Signal{}
}

func (e *bearTrendEval) Exit(i int, pos *Position) Signal {
	if sig := e.emaExit(i); sig.Action != ActionNone {
		return sig
	}
	return e.reboundExit(i, pos)
}

// reboundExit 从持仓以来的最低收盘反弹 3 倍 ATR；最低收盘从开仓价算起，开仓后没跌过也适用
func (e *bearTrendEval) reboundExit(i int, pos *Position) Signal {
	low := e.lowestClose(i, pos)
	close := e.c[i].Close
	atr := e.ind.ATRPct[i] * close
	if close >= low+bearTrendReboundATR*atr { // ATR 无效（NaN）时不成立
		return Signal{ActionCover, ReasonBearTrendRebound, fmt.Sprintf(
			"收盘 %.2f 比持仓以来的最低收盘 %.2f 反弹 %.1f%%，达到 %.0f 倍 ATR(%.2f)", close, low, (close/low-1)*100, bearTrendReboundATR, atr)}
	}
	return Signal{}
}

// lowestClose 持仓以来的最低收盘，从开仓价算起；第 i 根收盘后才开仓时就是开仓价
func (e *bearTrendEval) lowestClose(i int, pos *Position) float64 {
	low := pos.EntryPrice
	for _, c := range e.c[min(pos.EntryIndex, i+1) : i+1] {
		low = min(low, c.Close)
	}
	return low
}

// emaExit 连续 3 天收盘高于 EMA40
func (e *bearTrendEval) emaExit(i int) Signal {
	if i < bullTrendExitDays-1 {
		return Signal{}
	}
	for j := i - bullTrendExitDays + 1; j <= i; j++ {
		if !(e.c[j].Close > e.exitEMA[j]) { // EMA40 无效（NaN）时也不平
			return Signal{}
		}
	}
	return Signal{ActionCover, ReasonBearTrendExit, fmt.Sprintf(
		"连续 %d 天收盘高于 EMA%d，当天收盘 %.2f > %.2f", bullTrendExitDays, bullTrendExitEMA, e.c[i].Close, e.exitEMA[i])}
}

// EntryLevels 熊市空单没有目标价，用近期最低价作参考；认错位按开仓后没有再跌估算
func (e *bearTrendEval) EntryLevels(i int, code ReasonCode) (EntryLevels, bool) {
	if code != ReasonBearTrendEntry {
		return EntryLevels{}, false
	}
	rebound := e.c[i].Close * (1 + bearTrendReboundATR*e.ind.ATRPct[i])
	return lowLevels(e.c, i, fmt.Sprintf("收盘反弹 %.0f 倍 ATR（约 %.2f），或连续 %d 天收盘高于 EMA%d（当天 %.2f）",
		bearTrendReboundATR, rebound, bullTrendExitDays, bullTrendExitEMA, e.exitEMA[i])), true
}
