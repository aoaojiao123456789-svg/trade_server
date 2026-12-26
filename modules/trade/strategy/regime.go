package strategy

import (
	"fmt"
	"math"

	"github.com/TangSengDaoDao/TangSengDaoDaoServer/modules/trade/indicator"
)

// 市场阶段判断：
//   - 牛市：EMA20 > EMA60 > EMA120，ADX >= 25，且 10 天内创过 60 日收盘新高
//   - 熊市：EMA20 < EMA60，ADX >= 25，且 10 天内创过 60 日收盘新低
//   - 震荡市：其余情况（ADX 较低、均线缠绕，或价格已不再创新高/新低）
//
// 均线和 ADX 都滞后：急跌见底后即使已横盘反弹，空头排列和高 ADX 仍会维持一个多月，
// 所以牛熊还要求价格仍在创新高/新低。
//
// 熊市不要求 EMA60 < EMA120：暴涨之后 EMA120 远低于 EMA60，即使价格已腰斩也要几个月才能排成空头，
// 2018 年初、2020 年 3 月、2021 年 5 月的大跌都因此被当成震荡市（规则用 2018～2022 年数据挑选）。
//
// ATR 占比、布林带宽度衡量市场是否活跃，目前只记录供分析，不参与判断。
const (
	regimeEMAFast     = 20
	regimeEMAMid      = 60
	regimeEMASlow     = 120
	regimeDMIPeriod   = 14
	regimeADXTrend    = 25.0
	regimeExtremeBars = 60
	regimeFreshBars   = 10
	regimeATRPeriod   = 14
	regimeBBPeriod    = 20
	regimeBBMult      = 2.0
)

// RegimeIndicators 判断市场阶段用到的指标，下标与K线一一对应，数据不足时为 NaN
type RegimeIndicators struct {
	EMAFast       []float64
	EMAMid        []float64
	EMASlow       []float64
	ADX           []float64
	BarsSinceHigh []float64 // 距 60 日收盘新高的天数，0 表示当天就是新高
	BarsSinceLow  []float64 // 距 60 日收盘新低的天数，0 表示当天就是新低
	PlusDI        []float64
	MinusDI       []float64
	ATRPct        []float64 // ATR / 收盘价
	BBWidth       []float64 // 布林带宽度 / 中轨
}

// barsSinceExtreme 最近 period 根内的极值距今多少根；better(v, best) 判断 v 是否比 best 更极端，并列时取较早的一根
func barsSinceExtreme(values []float64, period int, better func(v, best float64) bool) []float64 {
	out := make([]float64, len(values))
	for i := range values {
		from := i - period + 1
		if from < 0 {
			from = 0
		}
		at := from
		for j := from + 1; j <= i; j++ {
			if better(values[j], values[at]) {
				at = j
			}
		}
		out[i] = float64(i - at)
	}
	return out
}

// CalcRegimeIndicators 按 TradingView 口径计算指标
func CalcRegimeIndicators(candles []Candle) RegimeIndicators {
	n := len(candles)
	closes := make([]float64, n)
	bars := make([]indicator.OHLCV, n)
	for i, c := range candles {
		closes[i] = c.Close
		bars[i] = indicator.OHLCV{Open: c.Open, High: c.High, Low: c.Low, Close: c.Close, Volume: c.Volume}
	}
	dmi := indicator.DMI(bars, regimeDMIPeriod, regimeDMIPeriod)
	atr := indicator.ATR(bars, regimeATRPeriod)
	basis := indicator.MA(closes, regimeBBPeriod)
	stdev := indicator.StdDev(closes, regimeBBPeriod)
	atrPct, bbWidth := make([]float64, n), make([]float64, n)
	for i := range closes {
		atrPct[i] = atr[i] / closes[i]
		bbWidth[i] = 2 * regimeBBMult * stdev[i] / basis[i]
	}
	return RegimeIndicators{
		EMAFast:       indicator.PineEMA(closes, regimeEMAFast),
		EMAMid:        indicator.PineEMA(closes, regimeEMAMid),
		EMASlow:       indicator.PineEMA(closes, regimeEMASlow),
		ADX:           dmi.ADX,
		BarsSinceHigh: barsSinceExtreme(closes, regimeExtremeBars, func(v, best float64) bool { return v > best }),
		BarsSinceLow:  barsSinceExtreme(closes, regimeExtremeBars, func(v, best float64) bool { return v < best }),
		PlusDI:        dmi.PlusDI,
		MinusDI:       dmi.MinusDI,
		ATRPct:        atrPct,
		BBWidth:       bbWidth,
	}
}

// Classify 第 i 根K线收盘时的市场阶段
func (r RegimeIndicators) Classify(i int) Market {
	fast, mid, slow, adx := r.EMAFast[i], r.EMAMid[i], r.EMASlow[i], r.ADX[i]
	if math.IsNaN(fast) || math.IsNaN(mid) || math.IsNaN(slow) || math.IsNaN(adx) {
		return MarketUnknown
	}
	if adx >= regimeADXTrend {
		if fast > mid && mid > slow && r.BarsSinceHigh[i] <= regimeFreshBars {
			return MarketBull
		}
		if fast < mid && r.BarsSinceLow[i] <= regimeFreshBars {
			return MarketBear
		}
	}
	return MarketRange
}

// ruleGroup 某个阶段的规则分组，附上该阶段的判断条件，须与 Classify 一致
func ruleGroup(m Market, setups ...Setup) RuleGroup {
	when := map[Market]string{
		MarketBull:  fmt.Sprintf("EMA%d > EMA%d > EMA%d，ADX ≥ %.0f，%d 天内创过 %d 日收盘新高", regimeEMAFast, regimeEMAMid, regimeEMASlow, regimeADXTrend, regimeFreshBars, regimeExtremeBars),
		MarketRange: "不符合牛市、熊市条件的其余时间",
		MarketBear:  fmt.Sprintf("EMA%d < EMA%d，ADX ≥ %.0f，%d 天内创过 %d 日收盘新低", regimeEMAFast, regimeEMAMid, regimeADXTrend, regimeFreshBars, regimeExtremeBars),
	}
	return RuleGroup{Market: m, Label: MarketLabels[m], When: when[m], Setups: setups}
}

// RegimeSegment 一段连续处于同一阶段的K线，闭区间
type RegimeSegment struct {
	Market     Market
	StartIndex int
	EndIndex   int
}

// RegimeSegments 把 candles[start:] 按市场阶段切分；candles 含指标预热数据
func RegimeSegments(candles []Candle, start int) []RegimeSegment {
	ind := CalcRegimeIndicators(candles)
	segments := []RegimeSegment{}
	for i := start; i < len(candles); i++ {
		m := ind.Classify(i)
		if last := len(segments) - 1; last >= 0 && segments[last].Market == m {
			segments[last].EndIndex = i
			continue
		}
		segments = append(segments, RegimeSegment{Market: m, StartIndex: i, EndIndex: i})
	}
	return segments
}
