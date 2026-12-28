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
// 四类买入，持仓由买入它的那一类规则卖出（空仓时，同时满足时按下面的顺序取第一个）：
//   - 趋势单：EMA5 上穿 EMA20、MACD 柱 > 0、K > D，且近 10 天内布林带曾收窄（宽度处于近 120 天最窄的 30%）；
//     EMA5 下穿 EMA20 时卖出；收盘比买入价高出 10% 以上后，出现看跌形态（长上影或看跌吞没）也卖出，不等均线把利润还回去
//   - 超跌单：近 3 天出现过 RSI < 35，且当天收阳、RSI 回升（先超跌、后企稳），EMA20 低于 EMA60 时不买（不接下跌趋势中的飞刀）；
//     收盘回到布林中轨时卖出，买入 5 天后仍未回到中轨也卖出
//   - 超跌形态单：近 3 天出现过 RSI < 35，且当天出现看涨形态（长下影或看涨吞没），不要求 EMA20 高于 EMA60；
//     收盘须低于布林中轨，否则一买就到卖点；卖出同超跌单
//   - 超跌突破单：近 10 天出现过 RSI < 35，且当天收阳、收盘从下往上突破布林中轨；收盘到达上轨，或跌回中轨下方时卖出
//
// 开空只做趋势单的反向：EMA5 下穿 EMA20、MACD 柱 < 0、K < D，且近期布林带曾收窄；EMA5 上穿 EMA20 时平仓。
// 还没下穿、但明天收盘价不变就会下穿时，也提前开空，其他条件相同（见 crossUnderNext）。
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
	ReasonRangePatternTP   ReasonCode = "range_pattern_tp"       // 趋势单盈利后出现看跌形态
	ReasonRangeOversold    ReasonCode = "range_oversold"         // RSI超跌后企稳
	ReasonRangeOversoldPat ReasonCode = "range_oversold_pattern" // RSI超跌后出现看涨形态
	ReasonRangeBreakout    ReasonCode = "range_breakout"         // 超跌后突破布林中轨
	ReasonRangeBBUpper     ReasonCode = "range_bb_upper"         // 突破单到达布林上轨
	ReasonRangeBreakFail   ReasonCode = "range_break_fail"       // 突破单跌回布林中轨下方
	ReasonRangeBBMid       ReasonCode = "range_bb_mid"           // 回到布林中轨
	ReasonRangeTimeout     ReasonCode = "range_oversold_timeout" // 超跌单限时离场

	ReasonRangeShortCross ReasonCode = "range_short_cross" // EMA死叉或即将死叉开空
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
	// 突破单要求近几天内（含当天）超跌过。3～20 天在 2018～2022 和 2023 年以后两段数据上都比不做突破单好；
	// 但 RSI 门槛改成 33、37、40 时多数更差，笔数也少（9 年 9 笔），效果有待观察
	rangeBreakoutBar = 10
	// 趋势单收盘浮盈达到该比例后，出现看跌形态就卖出。3%～30% 的门槛在 2018～2022 和 2023 年以后两段数据上都比只等死叉好；
	// 熊市空单、震荡市空单、牛市多单用同样的规则没有整体改善，所以只用于趋势多单
	rangePatternGain = 0.1
	// 趋势单要求近 rangeSqueezeDays 天内布林带宽度曾处于近 rangeSqueezeLook 天最窄的 rangeSqueezePct；
	// 收缩后的金叉更可能是变盘，刚剧烈波动后的金叉多是余波。用 2018～2022 年数据挑选
	rangeSqueezeLook = 120
	rangeSqueezeDays = 10
	rangeSqueezePct  = 0.3
	// 趋势单的缩量提醒：近 rangeVolDays 天均量低于再往前 rangeVolBase 天均量的 rangeVolThin 时，在买入原因里提示。
	// 只提醒、不影响买卖：2017 年以来 27 笔里提醒 11 笔、其中 10 笔亏，但门槛稍改结果就不稳，还会挡掉 2021-02 赚 52% 的那笔
	rangeVolDays    = 3
	rangeVolBase    = 20
	rangeVolThin    = 0.8
	rangeBBPeriod   = 20
	rangeBBMult     = 2.0
	rangeMACDFast   = 12 * 4
	rangeMACDSlow   = 26 * 4
	rangeMACDSignal = 9 * 4
)

func (RangeEMAMACD) Info() Info {
	return Info{
		ID:          "range_ema_macd",
		Name:        "EMA趋势 + RSI超跌",
		Market:      MarketRange,
		MarketLabel: MarketLabels[MarketRange],
		Source:      "我的策略.txt",
		Description: "趋势单：EMA5 上穿 EMA20、慢速 MACD 柱为正、K > D 且近期布林带收窄时买入，EMA5 下穿 EMA20 卖出，赚到 10% 后出现看跌形态也卖出；超跌单：近 3 天 RSI < 35 且当天收阳、RSI 回升时买入（EMA20 低于 EMA60 时不买），或近 3 天 RSI < 35 且当天出现看涨形态、收盘低于布林中轨时买入，回到布林中轨或买入 5 天后卖出；超跌突破单：近 10 天 RSI < 35 且当天收阳突破布林中轨时买入，到上轨或跌回中轨下方卖出",
		Notes: []string{
			"由 TradingView Pine Script「10/50 EMA + MACD + Bollinger Bands Strategy」优化而来，指标为 TradingView 口径",
			"原脚本均线条件比较的是常量 macdFast(48) 与 macdSlow(104)，永远不成立导致从不买入；已按意图改为比较 EMA5 与 EMA20",
			"原规则的买卖都依赖慢速 MACD 翻转，操作频率低且卖出滞后；现在 MACD 只用于过滤买入，卖出不再等待 MACD",
			"空单只做趋势单的反向，参数相同，没有单独挑选；超跌单的反向（超涨做空）试过后去掉：10 笔里只有 1 笔跌回布林中轨，合计亏损；原脚本仓位为 10% 权益，回测统一按满仓",
			"趋势空单不等 EMA5 真的下穿 EMA20：收盘时按“明天价格不变”推算，会下穿就提前开空。真正下穿那天往往已经跌了一段，提前后历史上 20 笔里有 7 笔早一两天开空，结果都更好；换成其他日线收盘时间检验也大多变好，但 2023 年以后改善不明显。如果之后没有真的下穿，仍按原来的平仓规则和止损处理",
			"原脚本布林带(20,2) 只绘图未参与信号；现在用中轨作为超跌单的卖出线",
			"趋势单增加 K > D 和布林带收窄过滤，减少弱势反弹和剧烈波动余波中的假金叉；曾有的收盘 > EMA60 过滤已去掉：它是用 2024 年以后的数据挑出来的，在 2018～2022 和 2023 年以后两段数据上都让收益变差（如挡掉了 2023-01-06 的启动）；超跌单增加低买高卖的机会，并要求收阳且 RSI 回升，避免在下跌途中买入",
			"趋势单买入时，如果近 3 天均量不到之前 20 天的 80%，买入原因里会提醒“缩量，小心假突破”；只提醒，不影响买卖",
			"超跌单买入 5 天后仍未回到布林中轨就卖出，避免反弹失败后一路拿到转熊（如 2018-03 那笔）",
			"EMA20 低于 EMA60 时不做超跌单：下跌趋势中 RSI 小幅回升就满仓买入，容易接到飞刀（如 2026-11-30 买入，5 天后亏 28.4%）；只过滤超跌单，趋势单不受影响",
			"超跌形态单不看 EMA20 和 EMA60 的关系，改由长下影或看涨吞没确认有人接盘。历史上多出 11 笔、赢 8 笔，利润主要来自其中 2 笔，笔数偏少，效果有待观察；熊市阶段加形态也不值得抄底，所以只在震荡市做",
			"超跌后突破布林中轨单独成一类：反弹单以中轨为目标，突破单站上中轨才算成立，所以卖法不同（如 2026-12-22，原来按反弹单买入，次日就因在中轨上方卖出）。不要求放量。历史上已平仓 9 笔、赢 5 笔，多数是几个点的小赚小亏，效果有待观察；不要求先超跌的话假突破太多，收益反而变差",
			"趋势单赚到 10% 后，出现长上影或看跌吞没就卖出：均线死叉来得晚，常把利润还回去不少。历史上只改变了 7 笔卖出，其中 5 笔更好、2 笔卖早了（如 2019-02 那笔），笔数偏少，以后的提升多半没有回测里那么大",
			"单独运行本策略时不会因市场阶段变化而平仓；市场阶段自适应策略转熊时清掉多单、转牛时清掉空单",
		},
		Options: []OptionInfo{},
		ReasonLabels: map[ReasonCode]string{
			ReasonRangeEMACrossUp:  "EMA金叉(MACD为正、K>D、布林收窄)",
			ReasonRangeEMACrossDwn: "EMA死叉",
			ReasonRangePatternTP:   "看跌形态止盈",
			ReasonRangeOversold:    "RSI超跌后企稳",
			ReasonRangeOversoldPat: "RSI超跌后出现看涨形态",
			ReasonRangeBreakout:    "超跌后突破布林中轨",
			ReasonRangeBBUpper:     "到达布林上轨",
			ReasonRangeBreakFail:   "跌回布林中轨下方",
			ReasonRangeBBMid:       "回到布林中轨",
			ReasonRangeTimeout:     "超跌限时离场",
			ReasonRangeShortCross:  "EMA死叉或即将死叉开空(MACD为负、K<D、布林收窄)",
			ReasonRangeCoverCross:  "EMA金叉平空",
		},
		EntryTypes: map[ReasonCode]EntryType{
			ReasonRangeEMACrossUp:  {"趋势单", "盘整之后短期均线向上穿过中期均线，可能启动一波上涨。买它是为了跟随趋势，EMA5 下穿 EMA20 才卖；赚到 10% 后出现长上影或看跌吞没，也先卖出"},
			ReasonRangeOversold:    {"超跌单", "近几天跌得过急，当天开始回升，且中期趋势没有走坏。买它是为了赚一段反弹，回到布林中轨就卖，5 天没回到也卖"},
			ReasonRangeOversoldPat: {"超跌形态单", "近几天跌得过急，当天出现长下影或看涨吞没，说明有人开始接盘。买它是为了赚一段反弹，回到布林中轨就卖，5 天没回到也卖"},
			ReasonRangeBreakout:    {"超跌突破单", "前些天跌得过急，现在收盘站上了布林中轨，可能由跌转涨。买它是为了跟随突破，到布林上轨就卖；收盘跌回中轨下方说明突破失败，也卖"},
			ReasonRangeShortCross:  {"趋势空单", "盘整之后短期均线向下穿过中期均线，或者明天就会穿过，可能启动一波下跌。做空是为了跟随下跌趋势，EMA5 上穿 EMA20 才平仓"},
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
	squeeze := fmt.Sprintf("近 %d 天内布林带收窄过（宽度处于近 %d 天最窄的 %.0f%%）", rangeSqueezeDays, rangeSqueezeLook, rangeSqueezePct*100)
	oversold := func(days int) string { return fmt.Sprintf("近 %d 天内 RSI 曾低于 %.0f", days, rangeRSIOversld) }
	rebound := []string{"收盘回到布林中轨", fmt.Sprintf("买入 %d 天后仍未回到中轨", rangeOversldHold)}
	return Rules{
		// 顺序与 Entry 的判断顺序一致
		Groups: []RuleGroup{ruleGroup(MarketRange,
			Setup{
				Code: ReasonRangeEMACrossUp, Side: DirectionLong, Label: "趋势单",
				Entry: []string{fmt.Sprintf("EMA%d 上穿 EMA%d", rangeEMAShort, rangeEMALong), "MACD 柱 > 0", "K > D", squeeze},
				Exit: []string{
					fmt.Sprintf("EMA%d 下穿 EMA%d", rangeEMAShort, rangeEMALong),
					fmt.Sprintf("赚到 %.0f%% 后，出现长上影或看跌吞没", rangePatternGain*100),
				},
			},
			Setup{
				Code: ReasonRangeOversold, Side: DirectionLong, Label: "超跌单",
				Entry: []string{oversold(rangeOversldBar), "当天收阳，RSI 回升", fmt.Sprintf("EMA%d 不低于 EMA%d", rangeEMALong, rangeEMATrend)},
				Exit:  rebound,
			},
			Setup{
				Code: ReasonRangeOversoldPat, Side: DirectionLong, Label: "超跌形态单",
				Entry: []string{oversold(rangeOversldBar), "当天出现长下影或看涨吞没", "收盘低于布林中轨"},
				Exit:  rebound,
			},
			Setup{
				Code: ReasonRangeBreakout, Side: DirectionLong, Label: "超跌突破单",
				Entry: []string{oversold(rangeBreakoutBar), "当天收阳，收盘从下往上突破布林中轨"},
				Exit:  []string{"收盘到达布林上轨", "收盘跌回布林中轨下方"},
			},
			Setup{
				Code: ReasonRangeShortCross, Side: DirectionShort, Label: "趋势空单",
				Entry: []string{fmt.Sprintf("EMA%d 下穿 EMA%d，或明天价格不变就会下穿", rangeEMAShort, rangeEMALong), "MACD 柱 < 0", "K < D", squeeze},
				Exit:  []string{fmt.Sprintf("EMA%d 上穿 EMA%d", rangeEMAShort, rangeEMALong)},
			},
		)},
		Common:     []CommonRule{{DirectionLong, "震荡市同一天满足多类多单时，按表中从上到下的顺序取第一类"}},
		Indicators: fmt.Sprintf("EMA、慢速 MACD(%d,%d,%d)、KDJ(9,3,3)、RSI(%d)、布林带(%d,%.0f)", rangeMACDFast, rangeMACDSlow, rangeMACDSignal, rangeRSIPeriod, rangeBBPeriod, rangeBBMult),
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

// thinVolumeTip 近几天明显缩量时返回接在买入原因后面的提醒，否则为空；历史不够或没有成交量时不提醒
func (e *rangeEMAMACDEval) thinVolumeTip(i int) string {
	start := i - rangeVolDays - rangeVolBase + 1
	if start < 0 {
		return ""
	}
	avg := func(candles []Candle) float64 {
		sum := 0.0
		for _, c := range candles {
			sum += c.Volume
		}
		return sum / float64(len(candles))
	}
	split := i - rangeVolDays + 1
	base := avg(e.c[start:split])
	if base <= 0 {
		return ""
	}
	ratio := avg(e.c[split:i+1]) / base
	if ratio >= rangeVolThin {
		return ""
	}
	return fmt.Sprintf("。⚠ 缩量提醒：近 %d 天均量只有之前 %d 天的 %.0f%%，小心假突破", rangeVolDays, rangeVolBase, math.Floor(ratio*100))
}

func (e *rangeEMAMACDEval) Entry(i int) Signal {
	ind := e.ind
	if e.trendEntry(i) {
		return Signal{ActionBuy, ReasonRangeEMACrossUp, fmt.Sprintf(
			"EMA5(%.2f) 上穿 EMA20(%.2f)，MACD 柱 %.2f > 0，K(%.1f) > D(%.1f)，近 %d 天布林带宽度最低处于 %.0f%% 分位",
			ind.EMAShort[i], ind.EMALong[i], ind.Delta[i], ind.K[i], ind.D[i], rangeSqueezeDays, ind.BBSqueeze[i]*100) + e.thinVolumeTip(i)}
	}
	if e.oversoldEntry(i) {
		k := e.c[i]
		return Signal{ActionBuy, ReasonRangeOversold, fmt.Sprintf(
			"近 %d 天 RSI 低于 %.0f，当天企稳：收阳(开 %.2f → 收 %.2f)，RSI 回升(%.1f → %.1f)，EMA20(%.2f) 不低于 EMA60(%.2f)",
			rangeOversldBar, rangeRSIOversld, k.Open, k.Close, ind.RSI[i-1], ind.RSI[i], ind.EMALong[i], ind.EMATrend[i])}
	}
	if e.recentOversold(i, rangeOversldBar) && e.c[i].Close < ind.BBBasis[i] {
		if name := bullishPattern(e.c, i); name != "" {
			return Signal{ActionBuy, ReasonRangeOversoldPat, fmt.Sprintf(
				"近 %d 天 RSI 低于 %.0f（当天 %.1f），当天出现%s(开 %.2f，高 %.2f，低 %.2f，收 %.2f)",
				rangeOversldBar, rangeRSIOversld, ind.RSI[i], name, e.c[i].Open, e.c[i].High, e.c[i].Low, e.c[i].Close)}
		}
	}
	if e.breakoutEntry(i) {
		return Signal{ActionBuy, ReasonRangeBreakout, fmt.Sprintf(
			"近 %d 天 RSI 曾低于 %.0f（当天 %.1f），当天收阳(开 %.2f → 收 %.2f)，收盘突破布林中轨(%.2f)",
			rangeBreakoutBar, rangeRSIOversld, ind.RSI[i], e.c[i].Open, e.c[i].Close, ind.BBBasis[i])}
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
	return e.recentOversold(i, rangeOversldBar)
}

// breakoutEntry 第 i 根K线收盘时是否满足超跌突破单买入条件
func (e *rangeEMAMACDEval) breakoutEntry(i int) bool {
	mid := e.ind.BBBasis
	return i > 0 && e.c[i].Close > e.c[i].Open && e.c[i].Close > mid[i] && e.c[i-1].Close <= mid[i-1] &&
		e.recentOversold(i, rangeBreakoutBar)
}

// recentOversold 近 days 天（含当天）是否出现过 RSI 超跌
func (e *rangeEMAMACDEval) recentOversold(i, days int) bool {
	for _, rsi := range e.ind.RSI[max(i-days+1, 0) : i+1] {
		if rsi < rangeRSIOversld {
			return true
		}
	}
	return false
}

// crossUnderNext EMA5 还没有下穿 EMA20，但下一根收盘价与第 i 根相同时就会下穿；同时返回推算出的下一根 EMA5、EMA20。
// 只用到第 i 根收盘为止的数据
func (e *rangeEMAMACDEval) crossUnderNext(i int) (short, long float64, ok bool) {
	close, s, l := e.c[i].Close, e.ind.EMAShort[i], e.ind.EMALong[i]
	short, long = s+(close-s)*2/(rangeEMAShort+1), l+(close-l)*2/(rangeEMALong+1)
	return short, long, s > l && short < long
}

// EntryShort 开空信号，条件与趋势单买入相反，另外即将下穿时提前开空
func (e *rangeEMAMACDEval) EntryShort(i int) Signal {
	ind := e.ind
	// 指标无效（NaN）时不成立
	if !(ind.Delta[i] < 0 && ind.K[i] < ind.D[i] && ind.BBSqueeze[i] <= rangeSqueezePct) {
		return Signal{}
	}
	var cross string
	if indicator.CrossUnder(ind.EMAShort, ind.EMALong, i) {
		cross = fmt.Sprintf("EMA5(%.2f) 下穿 EMA20(%.2f)", ind.EMAShort[i], ind.EMALong[i])
	} else if short, long, ok := e.crossUnderNext(i); ok {
		cross = fmt.Sprintf("EMA5(%.2f) 即将下穿 EMA20(%.2f)：明天价格不变就会变成 %.2f < %.2f", ind.EMAShort[i], ind.EMALong[i], short, long)
	} else {
		return Signal{}
	}
	return Signal{ActionShort, ReasonRangeShortCross, fmt.Sprintf(
		"%s，MACD 柱 %.2f < 0，K(%.1f) < D(%.1f)，近 %d 天布林带宽度最低处于 %.0f%% 分位",
		cross, ind.Delta[i], ind.K[i], ind.D[i], rangeSqueezeDays, ind.BBSqueeze[i]*100)}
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

// crossDown 趋势单的卖出信号：EMA5 下穿 EMA20
func (e *rangeEMAMACDEval) crossDown(i int) Signal {
	ind := e.ind
	if indicator.CrossUnder(ind.EMAShort, ind.EMALong, i) {
		return Signal{ActionSell, ReasonRangeEMACrossDwn, fmt.Sprintf(
			"EMA5(%.2f) 下穿 EMA20(%.2f)", ind.EMAShort[i], ind.EMALong[i])}
	}
	return Signal{}
}

func (e *rangeEMAMACDEval) Exit(i int, pos *Position) Signal {
	if pos.Short {
		return e.exitShort(i)
	}
	ind := e.ind
	// 买入信号在成交前一根K线收盘产生，据此判断这笔持仓属于哪一类
	switch e.Entry(pos.signalIndex()).Code {
	case ReasonRangeEMACrossUp:
		if sig := e.crossDown(i); sig.Action != ActionNone {
			return sig
		}
		// 成交当天刚开仓，从第二天起才看形态
		if gain := e.c[i].Close/pos.EntryPrice - 1; i > pos.EntryIndex && gain >= rangePatternGain {
			if name := bearishPattern(e.c, i); name != "" {
				return Signal{ActionSell, ReasonRangePatternTP, fmt.Sprintf(
					"收盘 %.2f 比买入价 %.2f 高 %.1f%%，出现%s", e.c[i].Close, pos.EntryPrice, gain*100, name)}
			}
		}
		return Signal{}
	case ReasonRangeBreakout:
		if e.c[i].Close >= ind.BBUpper[i] {
			return Signal{ActionSell, ReasonRangeBBUpper, fmt.Sprintf(
				"收盘 %.2f 到达布林上轨(%.2f)", e.c[i].Close, ind.BBUpper[i])}
		}
		if e.c[i].Close < ind.BBBasis[i] {
			return Signal{ActionSell, ReasonRangeBreakFail, fmt.Sprintf(
				"收盘 %.2f 跌回布林中轨(%.2f)下方，突破失败", e.c[i].Close, ind.BBBasis[i])}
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

// EntryLevels 超跌类单子的目标就是各自的卖出线；趋势单、趋势空单没有目标价，用近期高低点作参考
func (e *rangeEMAMACDEval) EntryLevels(i int, code ReasonCode) (EntryLevels, bool) {
	ind := e.ind
	switch code {
	case ReasonRangeEMACrossUp:
		return highLevels(e.c, i, fmt.Sprintf("EMA%d 下穿 EMA%d（当天 %.2f）", rangeEMAShort, rangeEMALong, ind.EMALong[i])), true
	case ReasonRangeShortCross:
		return lowLevels(e.c, i, fmt.Sprintf("EMA%d 上穿 EMA%d（当天 %.2f）", rangeEMAShort, rangeEMALong, ind.EMALong[i])), true
	case ReasonRangeOversold, ReasonRangeOversoldPat:
		return EntryLevels{Target: ind.BBBasis[i], TargetName: "布林中轨", Fixed: true, Fail: fmt.Sprintf("买入 %d 天后仍未回到中轨", rangeOversldHold)}, true
	case ReasonRangeBreakout:
		return EntryLevels{Target: ind.BBUpper[i], TargetName: "布林上轨", Fixed: true, Fail: fmt.Sprintf("收盘跌回布林中轨 %.2f 下方", ind.BBBasis[i])}, true
	}
	return EntryLevels{}, false
}
