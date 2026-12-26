package strategy

import (
	"fmt"

	"github.com/TangSengDaoDao/TangSengDaoDaoServer/modules/trade/indicator"
)

// BullTrend 牛市趋势持有：牛市阶段站上 EMA20 买入，一直持有到连续 3 天收盘低于 EMA40，只靠一波趋势赚钱，不做止盈
//
// 买入（空仓时）：市场阶段为牛市（见 regime.go）且收盘 > EMA20
//
// 卖出（持仓时）：连续 3 天收盘低于 EMA40，次日开盘卖出；短暂跌破后收回的不卖，避免在大行情中途被甩下车
//
// 15% 盘中止损暂时注释掉（见 UpdateStops）：止损是最后的防护，先不加，才能看清买卖规则本身的问题
type BullTrend struct{}

const (
	ReasonBullTrendEntry ReasonCode = "bull_trend_entry" // 牛市阶段站上EMA20
	ReasonBullTrendExit  ReasonCode = "bull_trend_exit"  // 连续3天低于EMA40
)

// 卖出规则的参数。2018～2022 和 2023 年以后两段数据上，EMA35～50 配合连续 2～4 天的结果都接近或好于原来的跌破 EMA60，
// 这里取中间值，不取收益最高的一组
const (
	bullTrendExitEMA  = 40
	bullTrendExitDays = 3
)

// bullTrendStopRate 固定止损比例
// const bullTrendStopRate = 0.15

func (BullTrend) Info() Info {
	return Info{
		ID:          "bull_trend",
		Name:        "牛市趋势持有",
		Market:      MarketBull,
		MarketLabel: MarketLabels[MarketBull],
		Description: "牛市阶段站上 EMA20 买入，持有到连续 3 天收盘低于 EMA40",
		Notes: []string{
			"替换 24X基因作为牛市阶段的策略：24X 频繁止盈且没有止损，2018～2023 年牛市单合计亏损 42.7%，最差一笔亏 46.3%",
			"规则只用 2018～2022 年数据挑选，选定后才看 2023 年以后的结果",
			"卖出规则原为收盘跌破 EMA60 就卖，现改为连续 3 天收盘低于 EMA40：两段历史都略好，且没有错过 2020-10 开始的大行情；单纯卖得更快（如跌破 EMA20、EMA30 就卖）会在大行情中途下车，收益反而下降",
			"15% 盘中止损暂时停用，先看清买卖规则本身的问题，之后再作为最后防护加回",
		},
		Options: []OptionInfo{},
		ReasonLabels: map[ReasonCode]string{
			ReasonBullTrendEntry: "牛市阶段站上EMA20",
			ReasonBullTrendExit:  "连续3天低于EMA40",
		},
		EntryTypes: map[ReasonCode]EntryType{
			ReasonBullTrendEntry: {"牛市单", "市场处于牛市阶段，价格在均线上方且近期创过新高。买它是为了拿住整段上涨，连续 3 天收盘低于 EMA40 才卖"},
		},
		Indicators: []IndicatorInfo{
			{"close", "收盘"}, {"ema20", "EMA20"}, {"ema40", "EMA40"}, {"ema60", "EMA60"}, {"ema120", "EMA120"},
			{"adx", "ADX"}, {"bars_since_high", "距60日新高天数"},
		},
		WarmupBars: regimeEMASlow + regimeDMIPeriod,
	}
}

func (BullTrend) Rules(p Params) Rules {
	return Rules{
		Indicators: fmt.Sprintf("EMA20、EMA40、EMA60、EMA120、ADX(14)、%d 日收盘新高", regimeExtremeBars),
		Buy:        "空仓时：市场阶段为牛市且收盘 > EMA20",
		Sell:       fmt.Sprintf("持仓时：连续 %d 天收盘 < EMA%d，次日开盘卖出", bullTrendExitDays, bullTrendExitEMA),
		Execution:  ExecutionRule(p.FeeRate),
	}
}

func (BullTrend) Prepare(candles []Candle, _ Params) Evaluator {
	closes := make([]float64, len(candles))
	for i, c := range candles {
		closes[i] = c.Close
	}
	return &bullTrendEval{c: candles, ind: CalcRegimeIndicators(candles), exitEMA: indicator.PineEMA(closes, bullTrendExitEMA)}
}

type bullTrendEval struct {
	c       []Candle
	ind     RegimeIndicators
	exitEMA []float64 // 卖出用的 EMA40
}

func (e *bullTrendEval) Snapshot(i int) map[string]float64 {
	ind := e.ind
	return snapshot(e.c[i], i, map[string][]float64{
		"ema20": ind.EMAFast, "ema40": e.exitEMA, "ema60": ind.EMAMid, "ema120": ind.EMASlow, "adx": ind.ADX, "bars_since_high": ind.BarsSinceHigh,
	})
}

// Ready 市场阶段可判断时指标都已有效
func (e *bullTrendEval) Ready(i int) bool {
	return e.ind.Classify(i) != MarketUnknown
}

func (e *bullTrendEval) Entry(i int) Signal {
	close, ema20 := e.c[i].Close, e.ind.EMAFast[i]
	if e.ind.Classify(i) == MarketBull && close > ema20 {
		return Signal{ActionBuy, ReasonBullTrendEntry, fmt.Sprintf("牛市阶段，收盘 %.2f > EMA20(%.2f)", close, ema20)}
	}
	return Signal{}
}

func (e *bullTrendEval) Exit(i int, _ *Position) Signal {
	if i < bullTrendExitDays-1 {
		return Signal{}
	}
	for j := i - bullTrendExitDays + 1; j <= i; j++ {
		if !(e.c[j].Close < e.exitEMA[j]) { // EMA40 无效（NaN）时也不卖
			return Signal{}
		}
	}
	return Signal{ActionSell, ReasonBullTrendExit, fmt.Sprintf(
		"连续 %d 天收盘低于 EMA%d，当天收盘 %.2f < %.2f", bullTrendExitDays, bullTrendExitEMA, e.c[i].Close, e.exitEMA[i])}
}

// UpdateStops 止损价固定为买入价的 85%（暂时停用）
// func (e *bullTrendEval) UpdateStops(_ int, pos *Position) {
// 	pos.SetStop(Stop{ReasonHardStop, pos.EntryPrice * (1 - bullTrendStopRate), "止损离场：跌破买入价 15%%，止损价 %.2f 被触发"})
// }
