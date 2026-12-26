package strategy

import (
	"fmt"
	"math"

	"github.com/TangSengDaoDao/TangSengDaoDaoServer/modules/trade/indicator"
)

// RangeEMAMACD 震荡市策略：由 TradingView Pine Script「10/50 EMA + MACD + Bollinger Bands Strategy」（我的策略.txt）优化而来
//
// 指标：EMA5、EMA20、EMA60，慢速 MACD(48,104,36)（标准参数×4），KDJ(9,3,3)，RSI(14)，布林带(20,2)
//
// 两类买入，持仓由买入它的那一类规则卖出（空仓时，同时满足按趋势单处理）：
//   - 趋势单：EMA5 上穿 EMA20、MACD 柱 > 0、K > D，且近 10 天内布林带曾收窄（宽度处于近 120 天最窄的 30%）；
//     EMA5 下穿 EMA20 时卖出
//   - 超跌单：近 3 天出现过 RSI < 35，且当天收阳、RSI 回升（先超跌、后企稳），EMA20 低于 EMA60 时不买（不接下跌趋势中的飞刀）；
//     收盘回到布林中轨时卖出，买入 5 天后仍未回到中轨也卖出
//
// 开空只做趋势单的反向：EMA5 下穿 EMA20、MACD 柱 < 0、K < D，且近期布林带曾收窄；EMA5 上穿 EMA20 时平仓。
// 超跌单的反向（RSI > 65 后转弱做空、等回中轨）试过后去掉：BTC 历史上 10 笔里只有 1 笔真的跌回中轨，合计亏损
//
// 与原脚本的差异：
//   - 原脚本均线条件比较的是两个常量 macdFast(48) 与 macdSlow(104)，永远不会成立，导致从不买入；
//     这里改为比较原脚本中已计算但未使用的 EMA5 与 EMA20
//   - 原脚本的买卖都依赖慢速 MACD 翻转，操作频率低且卖出滞后，这里 MACD 只用于过滤买入，卖出不再等待 MACD
//   - 原脚本仓位为 10% 权益，这里与引擎统一为满仓
type RangeEMAMACD struct{}

const (
	ReasonRangeEMACrossUp  ReasonCode = "range_ema_cross_up"     // EMA金叉，MACD柱为正、K>D，近期布林带收窄
	ReasonRangeEMACrossDwn ReasonCode = "range_ema_cross_down"   // EMA死叉
	ReasonRangeOversold    ReasonCode = "range_oversold"         // RSI超跌后企稳
	ReasonRangeBBMid       ReasonCode = "range_bb_mid"           // 回到布林中轨
	ReasonRangeTimeout     ReasonCode = "range_oversold_timeout" // 超跌单限时离场

	ReasonRangeShortCross ReasonCode = "range_short_cross" // EMA死叉开空
	ReasonRangeCoverCross ReasonCode = "range_cover_cross" // EMA金叉平空
)

const (
	rangeEMAShort   = 5
	rangeEMALong    = 20
	rangeEMATrend   = 60 // 超跌单的趋势过滤：EMA20 低于它时不买
	rangeRSIPeriod  = 14
	rangeRSIOversld = 35.0
	rangeOversldBar = 3 // 超跌信号的有效天数，含当天
	// 超跌单持仓天数上限（自成交日起），到期仍未回到中轨就卖出；用 2018～2022 年数据挑选
	rangeOversldHold = 5
	// 趋势单要求近 rangeSqueezeDays 天内布林带宽度曾处于近 rangeSqueezeLook 天最窄的 rangeSqueezePct；
	// 收缩后的金叉更可能是变盘，刚剧烈波动后的金叉多是余波。用 2018～2022 年数据挑选
	rangeSqueezeLook = 120
	rangeSqueezeDays = 10
	rangeSqueezePct  = 0.3
	rangeBBPeriod    = 20
	rangeBBMult      = 2.0
	rangeMACDFast    = 12 * 4
	rangeMACDSlow    = 26 * 4
	rangeMACDSignal  = 9 * 4
)

func (RangeEMAMACD) Info() Info {
	return Info{
		ID:          "range_ema_macd",
		Name:        "EMA趋势 + RSI超跌",
		Market:      MarketRange,
		MarketLabel: MarketLabels[MarketRange],
		Source:      "我的策略.txt",
		Description: "趋势单：EMA5 上穿 EMA20、慢速 MACD 柱为正、K > D 且近期布林带收窄时买入，EMA5 下穿 EMA20 卖出；超跌单：近 3 天 RSI < 35 且当天收阳、RSI 回升时买入（EMA20 低于 EMA60 时不买），回到布林中轨或买入 5 天后卖出",
		Notes: []string{
			"由 TradingView Pine Script「10/50 EMA + MACD + Bollinger Bands Strategy」优化而来，指标为 TradingView 口径",
			"原脚本均线条件比较的是常量 macdFast(48) 与 macdSlow(104)，永远不成立导致从不买入；已按意图改为比较 EMA5 与 EMA20",
			"原规则的买卖都依赖慢速 MACD 翻转，操作频率低且卖出滞后；现在 MACD 只用于过滤买入，卖出不再等待 MACD",
			"空单只做趋势单的反向，参数相同，没有单独挑选；超跌单的反向（超涨做空）试过后去掉：10 笔里只有 1 笔跌回布林中轨，合计亏损；原脚本仓位为 10% 权益，回测统一按满仓",
			"原脚本布林带(20,2) 只绘图未参与信号；现在用中轨作为超跌单的卖出线",
			"趋势单增加 K > D 和布林带收窄过滤，减少弱势反弹和剧烈波动余波中的假金叉；曾有的收盘 > EMA60 过滤已去掉：它是用 2024 年以后的数据挑出来的，在 2018～2022 和 2023 年以后两段数据上都让收益变差（如挡掉了 2023-01-06 的启动）；超跌单增加低买高卖的机会，并要求收阳且 RSI 回升，避免在下跌途中买入",
			"超跌单买入 5 天后仍未回到布林中轨就卖出，避免反弹失败后一路拿到转熊（如 2018-03 那笔）",
			"EMA20 低于 EMA60 时不做超跌单：下跌趋势中 RSI 小幅回升就满仓买入，容易接到飞刀（如 2026-11-30 买入，5 天后亏 28.4%）；只过滤超跌单，趋势单不受影响",
			"单独运行本策略时不会因市场阶段变化而平仓；市场阶段自适应策略转熊时清掉多单、转牛时清掉空单",
		},
		Options: []OptionInfo{},
		ReasonLabels: map[ReasonCode]string{
			ReasonRangeEMACrossUp:  "EMA金叉(MACD为正、K>D、布林收窄)",
			ReasonRangeEMACrossDwn: "EMA死叉",
			ReasonRangeOversold:    "RSI超跌后企稳",
			ReasonRangeBBMid:       "回到布林中轨",
			ReasonRangeTimeout:     "超跌限时离场",
			ReasonRangeShortCross:  "EMA死叉开空(MACD为负、K<D、布林收窄)",
			ReasonRangeCoverCross:  "EMA金叉平空",
		},
		EntryTypes: map[ReasonCode]EntryType{
			ReasonRangeEMACrossUp: {"趋势单", "盘整之后短期均线向上穿过中期均线，可能启动一波上涨。买它是为了跟随趋势，EMA5 下穿 EMA20 才卖"},
			ReasonRangeOversold:   {"超跌单", "近几天跌得过急，当天开始回升，且中期趋势没有走坏。买它是为了赚一段反弹，回到布林中轨就卖，5 天没回到也卖"},
			ReasonRangeShortCross: {"趋势空单", "盘整之后短期均线向下穿过中期均线，可能启动一波下跌。做空是为了跟随下跌趋势，EMA5 上穿 EMA20 才平仓"},
		},
		Indicators: []IndicatorInfo{
			{"close", "收盘"}, {"ema5", "EMA5"}, {"ema20", "EMA20"}, {"ema60", "EMA60"}, {"k", "K"}, {"d", "D"}, {"rsi", "RSI"}, {"delta", "MACD柱"}, {"macd", "MACD"},
			{"signal", "信号线"}, {"bb_upper", "布林上轨"}, {"bb_basis", "布林中轨"}, {"bb_lower", "布林下轨"}, {"bb_squeeze", "近10天布林宽度最低分位"},
		},
		// MACD 慢线 EMA104 + 信号线 EMA36 才成形，再留出收敛时间
		WarmupBars: 300,
		Directions: []Direction{DirectionLong, DirectionShort},
	}
}

func (RangeEMAMACD) Rules(p Params) Rules {
	return Rules{
		Indicators: "EMA5、EMA20、EMA60、MACD(48,104,36)（标准参数×4）、KDJ(9,3,3)、RSI(14)、布林带(20,2)",
		Buy:        "空仓时：①趋势单 — EMA5 上穿 EMA20、MACD 柱 > 0、K > D，且近 10 天内布林带宽度曾处于近 120 天最窄的 30%；②超跌单 — 近 3 天出现过 RSI < 35，且当天收阳、RSI 回升，EMA20 低于 EMA60 时不买",
		Sell:       "持仓时由买入它的规则卖出：趋势单 — EMA5 下穿 EMA20；超跌单 — 收盘回到布林中轨，或买入 5 天后仍未回到中轨",
		Short:      "空仓时：趋势空单 — EMA5 下穿 EMA20、MACD 柱 < 0、K < D，且近 10 天内布林带宽度曾处于近 120 天最窄的 30%",
		Cover:      "持有空单时：EMA5 上穿 EMA20",
		StopLoss:   StopRule(p.StopRate),
		Execution:  ExecutionRule(p),
	}
}

// RangeEMAMACDIndicators 震荡市策略用到的指标
type RangeEMAMACDIndicators struct {
	EMAShort []float64
	EMALong  []float64
	EMATrend []float64
	K        []float64
	D        []float64
	RSI      []float64
	MACD     []float64
	Signal   []float64
	Delta    []float64
	BBBasis  []float64
	BBUpper  []float64
	BBLower  []float64
	// BBSqueeze 近 rangeSqueezeDays 天里，布林带宽度在近 rangeSqueezeLook 天中所处分位的最小值（0 最窄，1 最宽）
	BBSqueeze []float64
}

// CalcRangeEMAMACDIndicators 按 TradingView 口径计算指标，KDJ 为通达信口径
func CalcRangeEMAMACDIndicators(candles []Candle) RangeEMAMACDIndicators {
	n := len(candles)
	closes := make([]float64, n)
	bars := make([]indicator.Bar, n)
	for i, c := range candles {
		closes[i] = c.Close
		bars[i] = indicator.Bar{High: c.High, Low: c.Low, Close: c.Close}
	}
	kdj := indicator.KDJ(bars)
	macd := indicator.PineMACD(closes, rangeMACDFast, rangeMACDSlow, rangeMACDSignal)
	basis := indicator.MA(closes, rangeBBPeriod)
	stdev := indicator.StdDev(closes, rangeBBPeriod)
	upper, lower := make([]float64, n), make([]float64, n)
	for i := range closes {
		upper[i] = basis[i] + rangeBBMult*stdev[i]
		lower[i] = basis[i] - rangeBBMult*stdev[i]
	}
	return RangeEMAMACDIndicators{
		EMAShort:  indicator.PineEMA(closes, rangeEMAShort),
		EMALong:   indicator.PineEMA(closes, rangeEMALong),
		EMATrend:  indicator.PineEMA(closes, rangeEMATrend),
		K:         kdj.K,
		D:         kdj.D,
		RSI:       indicator.RSI(closes, rangeRSIPeriod),
		MACD:      macd.MACD,
		Signal:    macd.Signal,
		Delta:     macd.Hist,
		BBBasis:   basis,
		BBUpper:   upper,
		BBLower:   lower,
		BBSqueeze: bbSqueeze(upper, lower, basis),
	}
}

// bbSqueeze 布林带收窄程度：先算每天的宽度（上轨-下轨）/中轨 在近 rangeSqueezeLook 天中的分位（含当天，跳过无效值），
// 再取近 rangeSqueezeDays 天里的最小分位；宽度无效时为 NaN
func bbSqueeze(upper, lower, basis []float64) []float64 {
	n := len(basis)
	width, rank, out := make([]float64, n), make([]float64, n), make([]float64, n)
	for i := range basis {
		width[i] = (upper[i] - lower[i]) / basis[i]
	}
	for i := range width {
		rank[i] = math.NaN()
		if math.IsNaN(width[i]) {
			continue
		}
		cnt, le := 0, 0
		for j := max(i-rangeSqueezeLook+1, 0); j <= i; j++ {
			if math.IsNaN(width[j]) {
				continue
			}
			cnt++
			if width[j] <= width[i] {
				le++
			}
		}
		rank[i] = float64(le) / float64(cnt)
	}
	for i := range rank {
		out[i] = math.NaN()
		for j := max(i-rangeSqueezeDays+1, 0); j <= i; j++ {
			if !math.IsNaN(rank[j]) && (math.IsNaN(out[i]) || rank[j] < out[i]) {
				out[i] = rank[j]
			}
		}
	}
	return out
}

func (RangeEMAMACD) Prepare(candles []Candle, _ Params) Evaluator {
	return &rangeEMAMACDEval{c: candles, ind: CalcRangeEMAMACDIndicators(candles)}
}

type rangeEMAMACDEval struct {
	c   []Candle
	ind RangeEMAMACDIndicators
}

func (e *rangeEMAMACDEval) Snapshot(i int) map[string]float64 {
	ind := e.ind
	return snapshot(e.c[i], i, map[string][]float64{
		"ema5": ind.EMAShort, "ema20": ind.EMALong, "ema60": ind.EMATrend, "k": ind.K, "d": ind.D, "rsi": ind.RSI,
		"macd": ind.MACD, "signal": ind.Signal, "delta": ind.Delta,
		"bb_basis": ind.BBBasis, "bb_upper": ind.BBUpper, "bb_lower": ind.BBLower, "bb_squeeze": ind.BBSqueeze,
	})
}

// Ready 慢速 MACD 成形最晚，它有效时其余指标也都有效
func (e *rangeEMAMACDEval) Ready(i int) bool {
	return !math.IsNaN(e.ind.Delta[i])
}

// trendEntry 第 i 根K线收盘时是否满足趋势单买入条件
func (e *rangeEMAMACDEval) trendEntry(i int) bool {
	ind := e.ind
	return indicator.CrossOver(ind.EMAShort, ind.EMALong, i) && ind.Delta[i] > 0 && ind.K[i] > ind.D[i] &&
		ind.BBSqueeze[i] <= rangeSqueezePct
}

func (e *rangeEMAMACDEval) Entry(i int) Signal {
	ind := e.ind
	if e.trendEntry(i) {
		return Signal{ActionBuy, ReasonRangeEMACrossUp, fmt.Sprintf(
			"EMA5(%.2f) 上穿 EMA20(%.2f)，MACD 柱 %.2f > 0，K(%.1f) > D(%.1f)，近 %d 天布林带宽度最低处于 %.0f%% 分位",
			ind.EMAShort[i], ind.EMALong[i], ind.Delta[i], ind.K[i], ind.D[i], rangeSqueezeDays, ind.BBSqueeze[i]*100)}
	}
	if e.oversoldEntry(i) {
		k := e.c[i]
		return Signal{ActionBuy, ReasonRangeOversold, fmt.Sprintf(
			"近 %d 天 RSI 低于 %.0f，当天企稳：收阳(开 %.2f → 收 %.2f)，RSI 回升(%.1f → %.1f)，EMA20(%.2f) 不低于 EMA60(%.2f)",
			rangeOversldBar, rangeRSIOversld, k.Open, k.Close, ind.RSI[i-1], ind.RSI[i], ind.EMALong[i], ind.EMATrend[i])}
	}
	return Signal{}
}

// oversoldEntry 第 i 根K线收盘时是否满足超跌单买入条件
func (e *rangeEMAMACDEval) oversoldEntry(i int) bool {
	ind := e.ind
	if i == 0 || e.c[i].Close <= e.c[i].Open || ind.RSI[i] <= ind.RSI[i-1] {
		return false
	}
	if ind.EMALong[i] < ind.EMATrend[i] {
		return false
	}
	from := i - rangeOversldBar + 1
	if from < 0 {
		from = 0
	}
	for _, rsi := range ind.RSI[from : i+1] {
		if rsi < rangeRSIOversld {
			return true
		}
	}
	return false
}

// shortTrendEntry 趋势空单条件，与 trendEntry 相反
func (e *rangeEMAMACDEval) shortTrendEntry(i int) bool {
	ind := e.ind
	return indicator.CrossUnder(ind.EMAShort, ind.EMALong, i) && ind.Delta[i] < 0 && ind.K[i] < ind.D[i] &&
		ind.BBSqueeze[i] <= rangeSqueezePct
}

// EntryShort 开空信号，条件与趋势单买入相反
func (e *rangeEMAMACDEval) EntryShort(i int) Signal {
	ind := e.ind
	if e.shortTrendEntry(i) {
		return Signal{ActionShort, ReasonRangeShortCross, fmt.Sprintf(
			"EMA5(%.2f) 下穿 EMA20(%.2f)，MACD 柱 %.2f < 0，K(%.1f) < D(%.1f)，近 %d 天布林带宽度最低处于 %.0f%% 分位",
			ind.EMAShort[i], ind.EMALong[i], ind.Delta[i], ind.K[i], ind.D[i], rangeSqueezeDays, ind.BBSqueeze[i]*100)}
	}
	return Signal{}
}

// exitShort 平空信号，与趋势单卖出相反
func (e *rangeEMAMACDEval) exitShort(i int) Signal {
	ind := e.ind
	if indicator.CrossOver(ind.EMAShort, ind.EMALong, i) {
		return Signal{ActionCover, ReasonRangeCoverCross, fmt.Sprintf(
			"EMA5(%.2f) 上穿 EMA20(%.2f)", ind.EMAShort[i], ind.EMALong[i])}
	}
	return Signal{}
}

func (e *rangeEMAMACDEval) Exit(i int, pos *Position) Signal {
	if pos.Short {
		return e.exitShort(i)
	}
	ind := e.ind
	// 买入信号在成交前一根K线收盘产生，据此判断这笔持仓属于哪一类
	if e.trendEntry(pos.EntryIndex - 1) {
		if indicator.CrossUnder(ind.EMAShort, ind.EMALong, i) {
			return Signal{ActionSell, ReasonRangeEMACrossDwn, fmt.Sprintf(
				"EMA5(%.2f) 下穿 EMA20(%.2f)", ind.EMAShort[i], ind.EMALong[i])}
		}
		return Signal{}
	}
	if e.c[i].Close >= ind.BBBasis[i] {
		return Signal{ActionSell, ReasonRangeBBMid, fmt.Sprintf(
			"收盘 %.2f 回到布林中轨(%.2f)", e.c[i].Close, ind.BBBasis[i])}
	}
	// 抢反弹应该很快见效：几天都没回到中轨，说明反弹失败，不再等到转熊
	if held := i - pos.EntryIndex; held >= rangeOversldHold {
		return Signal{ActionSell, ReasonRangeTimeout, fmt.Sprintf(
			"买入后 %d 天仍未回到布林中轨(收盘 %.2f < 中轨 %.2f)，限时离场", held, e.c[i].Close, ind.BBBasis[i])}
	}
	return Signal{}
}
