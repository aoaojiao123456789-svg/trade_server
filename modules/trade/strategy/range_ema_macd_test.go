package strategy

import (
	"math"
	"strings"
	"testing"
)

// rangeFlat 构造 n 根价格为 100 的K线，及无信号的指标：EMA5 > EMA20 = EMA60、MACD 柱为负、K > D、RSI 中性
func rangeFlat(n int) ([]Candle, RangeEMAMACDIndicators) {
	c := make([]Candle, n)
	for i := range c {
		c[i] = Candle{Time: int64(i), Open: 100, High: 100, Low: 100, Close: 100, Volume: 1}
	}
	return c, RangeEMAMACDIndicators{
		EMAShort: fill(n, 101), EMALong: fill(n, 100), EMATrend: fill(n, 100), K: fill(n, 60), D: fill(n, 50), RSI: fill(n, 50),
		MACD: fill(n, 0), Signal: fill(n, 1), Delta: fill(n, -1),
		BBBasis: fill(n, 100), BBUpper: fill(n, 110), BBLower: fill(n, 90), BBSqueeze: fill(n, 0.1),
	}
}

func runRange(c []Candle, ind RangeEMAMACDIndicators) Result {
	return Simulate(&rangeEMAMACDEval{c: c, ind: ind}, c, 0, 1000, Params{})
}

func TestRangeBuyEMACrossAndSellEMACross(t *testing.T) {
	c, ind := rangeFlat(6)
	ind.EMAShort = []float64{99, 101, 101, 99, 99, 99} // 第1根 EMA5 上穿 EMA20，第3根下穿
	ind.Delta = fill(6, 1)                             // MACD 柱全程为正：卖出不应等待柱翻负
	c[2].Open, c[4].Open = 101, 105

	res := runRange(c, ind)
	if len(res.Trades) != 2 {
		t.Fatalf("trades = %+v", res.Trades)
	}
	buy, sell := res.Trades[0], res.Trades[1]
	if buy.ReasonCode != ReasonRangeEMACrossUp || buy.Time != 2 || buy.Price != 101 {
		t.Errorf("buy = %+v", buy)
	}
	if sell.ReasonCode != ReasonRangeEMACrossDwn || sell.Time != 4 || sell.Price != 105 {
		t.Errorf("sell = %+v", sell)
	}
	if buy.Indicators["ema5"] != 101 || buy.Indicators["delta"] != 1 || buy.Indicators["bb_upper"] != 110 {
		t.Errorf("snapshot = %v", buy.Indicators)
	}
}

func TestRangeEntryConditions(t *testing.T) {
	// MACD 柱上穿 0 且 EMA5 > EMA20，但没有 EMA 金叉：不买
	c, ind := rangeFlat(4)
	ind.Delta[1] = 1
	if res := runRange(c, ind); len(res.Trades) != 0 {
		t.Errorf("没有 EMA 金叉时不应买入: %+v", res.Trades)
	}

	// EMA 金叉但 MACD 柱为负：不买
	c, ind = rangeFlat(4)
	ind.EMAShort = []float64{99, 101, 101, 101}
	if res := runRange(c, ind); len(res.Trades) != 0 {
		t.Errorf("MACD 柱为负时不应买入: %+v", res.Trades)
	}

	// 已去掉 EMA60 过滤：EMA 金叉、MACD 柱为正且 K > D 就买入趋势单
	c, ind = rangeFlat(4)
	ind.EMAShort = []float64{99, 101, 101, 101}
	ind.Delta = fill(4, 1)
	if res := runRange(c, ind); len(res.Trades) != 1 || res.Trades[0].ReasonCode != ReasonRangeEMACrossUp {
		t.Errorf("满足金叉、MACD 柱为正、K > D 时应买入趋势单: %+v", res.Trades)
	}

	// 其余条件都满足，但 K 不大于 D：不买
	c, ind = rangeFlat(4)
	ind.EMAShort = []float64{99, 101, 101, 101}
	ind.Delta = fill(4, 1)
	ind.K = fill(4, 50)
	if res := runRange(c, ind); len(res.Trades) != 0 {
		t.Errorf("K <= D 时不应买入趋势单: %+v", res.Trades)
	}

	// 其余条件都满足，但近 10 天布林带没有收窄：不买
	c, ind = rangeFlat(4)
	ind.EMAShort = []float64{99, 101, 101, 101}
	ind.Delta = fill(4, 1)
	ind.BBSqueeze = fill(4, 0.31)
	if res := runRange(c, ind); len(res.Trades) != 0 {
		t.Errorf("布林带未收窄时不应买入趋势单: %+v", res.Trades)
	}

	// 超跌单的买入条件：近 3 天 RSI < 35、当天收阳、RSI 回升，缺一不可
	notBought := []struct {
		name string
		rsi  []float64
		open float64 // 第3根的开盘价，收盘为 100
	}{
		{"下跌中 RSI 仍在走低", []float64{50, 32, 31, 30}, 99},
		{"收阳但 RSI 未回升", []float64{50, 30, 30, 30}, 99},
		{"RSI 回升但未收阳", []float64{50, 40, 30, 32}, 100},
		{"RSI 恰好等于 35 不算超跌", []float64{50, 35, 36, 37}, 99},
		{"超跌已超过 3 天", []float64{30, 40, 45, 50}, 99},
	}
	for _, tc := range notBought {
		c, ind = rangeFlat(4)
		ind.RSI = tc.rsi
		c[3].Open = tc.open
		if res := runRange(c, ind); len(res.Trades) != 0 {
			t.Errorf("%s: 不应买入 %+v", tc.name, res.Trades)
		}
	}
}

func TestRangeOversoldBuyAndBBMidSell(t *testing.T) {
	c, ind := rangeFlat(7)
	ind.RSI = []float64{50, 30, 28, 32, 50, 50, 50}            // 第2根最低，第3根回升
	c[3].Open = 99                                             // 第3根收阳 → 第4根开盘买入
	ind.BBBasis = []float64{110, 110, 110, 110, 110, 100, 100} // 第5根收盘回到中轨 → 第6根开盘卖出
	// 持仓期间 EMA 死叉不应卖出超跌单
	ind.EMAShort = []float64{101, 101, 101, 101, 99, 99, 99}
	c[4].Open, c[6].Open = 95, 104

	res := runRange(c, ind)
	if len(res.Trades) != 2 {
		t.Fatalf("trades = %+v", res.Trades)
	}
	buy, sell := res.Trades[0], res.Trades[1]
	if buy.ReasonCode != ReasonRangeOversold || buy.Time != 4 || buy.Price != 95 || buy.Indicators["rsi"] != 32 {
		t.Errorf("buy = %+v", buy)
	}
	if sell.ReasonCode != ReasonRangeBBMid || sell.Time != 6 || sell.Price != 104 {
		t.Errorf("sell = %+v", sell)
	}
}

func TestRangeOversoldTrendFilter(t *testing.T) {
	// 超跌单其余条件都满足，只看信号当天（第3根）EMA20(100) 与 EMA60 的关系
	cases := []struct {
		name   string
		ema60  []float64
		trades int
	}{
		{"EMA20 低于 EMA60 时不买", []float64{100, 100, 100, 100.01, 100}, 0},
		{"EMA20 等于 EMA60 时可以买", []float64{100, 100, 100, 100, 100}, 1},
		{"EMA20 高于 EMA60 时可以买", []float64{100, 100, 100, 99, 100}, 1},
		{"只看信号当天，此前低于 EMA60 不影响", []float64{101, 101, 101, 99, 101}, 1},
	}
	for _, tc := range cases {
		c, ind := rangeFlat(5)
		ind.RSI = []float64{50, 30, 28, 32, 50}
		c[3].Open = 99
		ind.EMATrend = tc.ema60
		ind.BBBasis = fill(5, 110)
		res := runRange(c, ind)
		if len(res.Trades) != tc.trades {
			t.Errorf("%s: trades = %+v", tc.name, res.Trades)
			continue
		}
		if tc.trades == 1 && (res.Trades[0].ReasonCode != ReasonRangeOversold || res.Trades[0].Indicators["ema60"] != tc.ema60[3]) {
			t.Errorf("%s: buy = %+v", tc.name, res.Trades[0])
		}
	}

	// 趋势单不受过滤影响
	c, ind := rangeFlat(4)
	ind.EMAShort = []float64{99, 101, 101, 101}
	ind.Delta = fill(4, 1)
	ind.EMATrend = fill(4, 120)
	if res := runRange(c, ind); len(res.Trades) != 1 || res.Trades[0].ReasonCode != ReasonRangeEMACrossUp {
		t.Errorf("EMA20 低于 EMA60 时仍应买入趋势单: %+v", res.Trades)
	}
}

func TestRangeOversoldPattern(t *testing.T) {
	// 第3根为长下影，EMA20 低于 EMA60（原超跌单不买）；第4根开盘买入
	setup := func(rsi []float64) ([]Candle, RangeEMAMACDIndicators) {
		c, ind := rangeFlat(11)
		copy(ind.RSI, rsi)
		ind.EMATrend = fill(11, 120)
		ind.BBBasis = fill(11, 110)
		c[3] = Candle{Time: 3, Open: 100, High: 100.5, Low: 92, Close: 100, Volume: 1}
		c[4].Open, c[6].Open, c[10].Open = 95, 104, 97
		return c, ind
	}
	c, ind := setup([]float64{50, 34, 40, 40})
	ind.BBBasis[5] = 100 // 第5根收盘回到中轨
	res := runRange(c, ind)
	if len(res.Trades) != 2 || res.Trades[0].ReasonCode != ReasonRangeOversoldPat || res.Trades[0].Time != 4 || res.Trades[0].Price != 95 ||
		res.Trades[1].ReasonCode != ReasonRangeBBMid || res.Trades[1].Time != 6 {
		t.Fatalf("应按超跌形态单买入、回中轨卖出: %+v", res.Trades)
	}
	// 一直没回到中轨：5 天后离场
	c, ind = setup([]float64{50, 34, 40, 40})
	if res := runRange(c, ind); len(res.Trades) != 2 || res.Trades[1].ReasonCode != ReasonRangeTimeout || res.Trades[1].Time != 10 {
		t.Errorf("应 5 天后离场: %+v", res.Trades)
	}
	// 近 3 天没有超跌，或没有看涨形态：不买
	c, ind = setup([]float64{34, 40, 40, 40})
	if res := runRange(c, ind); len(res.Trades) != 0 {
		t.Errorf("超跌已过 3 天不应买入: %+v", res.Trades)
	}
	c, ind = setup([]float64{50, 34, 40, 40})
	c[3].Low = 100
	if res := runRange(c, ind); len(res.Trades) != 0 {
		t.Errorf("没有看涨形态不应买入: %+v", res.Trades)
	}
	// 同时满足原超跌单时仍按原超跌单
	c, ind = setup([]float64{50, 30, 28, 32})
	ind.EMATrend = fill(11, 100)
	c[3].Open = 99.5
	if res := runRange(c, ind); len(res.Trades) == 0 || res.Trades[0].ReasonCode != ReasonRangeOversold {
		t.Errorf("应优先按原超跌单: %+v", res.Trades)
	}
}

func TestRangeBreakout(t *testing.T) {
	// 第1根超跌；第9根收阳，收盘 100 从下往上突破中轨 → 第10根开盘买入。EMA20 低于 EMA60，不影响突破单
	setup := func() ([]Candle, RangeEMAMACDIndicators) {
		c, ind := rangeFlat(20)
		ind.RSI[1] = 34
		ind.EMATrend = fill(20, 120)
		ind.BBBasis = fill(20, 105)
		for i := 9; i < 20; i++ {
			ind.BBBasis[i] = 99
		}
		c[9].Open = 98
		c[10].Open = 101
		return c, ind
	}

	// 一直在中轨和上轨之间：不受 5 天限时影响，继续持有
	c, ind := setup()
	res := runRange(c, ind)
	if len(res.Trades) != 1 || res.Trades[0].ReasonCode != ReasonRangeBreakout || res.Trades[0].Time != 10 || res.Trades[0].Price != 101 {
		t.Fatalf("应按超跌突破单买入并持有: %+v", res.Trades)
	}
	// 第12根到达上轨 / 跌回中轨下方 → 第13根开盘卖出
	c, ind = setup()
	ind.BBUpper[12] = 100
	if res := runRange(c, ind); len(res.Trades) != 2 || res.Trades[1].ReasonCode != ReasonRangeBBUpper || res.Trades[1].Time != 13 {
		t.Errorf("到达上轨应卖出: %+v", res.Trades)
	}
	c, ind = setup()
	ind.BBBasis[12] = 100.5
	if res := runRange(c, ind); len(res.Trades) < 2 || res.Trades[1].ReasonCode != ReasonRangeBreakFail || res.Trades[1].Time != 13 {
		t.Errorf("跌回中轨下方应卖出: %+v", res.Trades)
	}

	for name, edit := range map[string]func([]Candle, RangeEMAMACDIndicators){
		"RSI 恰好 35 不算超跌": func(_ []Candle, ind RangeEMAMACDIndicators) { ind.RSI[1] = 35 },
		"没有收阳":           func(c []Candle, _ RangeEMAMACDIndicators) { c[9].Open = 100 },
		"前一天已在中轨上方": func(_ []Candle, ind RangeEMAMACDIndicators) {
			for i := range ind.BBBasis {
				ind.BBBasis[i] = 99
			}
		},
	} {
		c, ind := setup()
		edit(c, ind)
		// 只看第9根的信号
		if sig := (&rangeEMAMACDEval{c: c, ind: ind}).Entry(9); sig.Action != ActionNone {
			t.Errorf("%s: 不应买入 %+v", name, sig)
		}
	}

	// 超跌的有效期为 10 天：第1根超跌，第10根突破仍算，第11根突破不算
	for day, want := range map[int]ReasonCode{10: ReasonRangeBreakout, 11: ""} {
		c, ind := setup()
		for i := 9; i < day; i++ {
			ind.BBBasis[i] = 105
		}
		c[day].Open = 98
		if sig := (&rangeEMAMACDEval{c: c, ind: ind}).Entry(day); sig.Code != want {
			t.Errorf("第%d根突破: %+v, want %q", day, sig, want)
		}
	}

	// 看涨形态但收盘已在中轨上方：不再算超跌形态单，按突破单处理
	c, ind = setup()
	ind.RSI[8] = 34
	c[9] = Candle{Time: 9, Open: 99.5, High: 100.2, Low: 92, Close: 100, Volume: 1}
	if sig := (&rangeEMAMACDEval{c: c, ind: ind}).Entry(9); sig.Code != ReasonRangeBreakout {
		t.Errorf("中轨上方的看涨形态应按突破单: %+v", sig)
	}
	// 没有突破（前一天就在中轨上方）时也不按超跌形态单买
	ind.BBBasis[8] = 99
	if sig := (&rangeEMAMACDEval{c: c, ind: ind}).Entry(9); sig.Action != ActionNone {
		t.Errorf("中轨上方的看涨形态不应买入: %+v", sig)
	}
}

func TestRangeOversoldTimeout(t *testing.T) {
	c, ind := rangeFlat(11)
	ind.RSI = []float64{50, 30, 28, 32, 50, 50, 50, 50, 50, 50, 50}
	c[3].Open = 99              // 第3根收阳 → 第4根开盘买入
	ind.BBBasis = fill(11, 110) // 一直没回到中轨
	c[10].Open = 97

	res := runRange(c, ind)
	if len(res.Trades) != 2 {
		t.Fatalf("trades = %+v", res.Trades)
	}
	// 第4根成交，第9根收盘已持有 5 天 → 第10根开盘卖出；第8根（4 天）不应卖
	sell := res.Trades[1]
	if sell.ReasonCode != ReasonRangeTimeout || sell.SignalTime != 9 || sell.Time != 10 || sell.Price != 97 {
		t.Errorf("sell = %+v", sell)
	}
}

func TestRangeTrendTakesPriorityAndExitsByEMA(t *testing.T) {
	// 同一根同时满足趋势单和超跌单：按趋势单处理，回到中轨不卖，EMA 死叉才卖
	c, ind := rangeFlat(6)
	ind.EMAShort = []float64{99, 101, 101, 101, 99, 99}
	ind.Delta = fill(6, 1)
	ind.RSI[1] = 30
	res := runRange(c, ind)
	if len(res.Trades) != 2 || res.Trades[0].ReasonCode != ReasonRangeEMACrossUp ||
		res.Trades[1].ReasonCode != ReasonRangeEMACrossDwn || res.Trades[1].Time != 5 {
		t.Fatalf("trades = %+v", res.Trades)
	}
}

func TestRangeTrendPatternTakeProfit(t *testing.T) {
	// 第1根金叉 → 第2根开盘 100 买入；第4根为长上影，EMA 一直没有死叉
	run := func(closeAt4 float64, oversold bool) Result {
		c, ind := rangeFlat(7)
		if oversold {
			ind.RSI = []float64{30, 32, 50, 50, 50, 50, 50}
			c[1].Open = 99
			ind.BBBasis = fill(7, 200)
		} else {
			ind.EMAShort = []float64{99, 101, 101, 101, 101, 101, 101}
			ind.Delta = fill(7, 1)
		}
		c[4] = Candle{Time: 4, Open: closeAt4, High: closeAt4 + 8, Low: closeAt4 - 1, Close: closeAt4, Volume: 1}
		c[5].Open = 111
		return runRange(c, ind)
	}
	res := run(110, false)
	if len(res.Trades) != 2 || res.Trades[1].ReasonCode != ReasonRangePatternTP || res.Trades[1].SignalTime != 4 ||
		res.Trades[1].Time != 5 || res.Trades[1].Price != 111 {
		t.Fatalf("浮盈 10%% 且出现长上影应次日卖出: %+v", res.Trades)
	}
	if res := run(109, false); len(res.Trades) != 1 {
		t.Errorf("浮盈不到 10%% 时不应因形态卖出: %+v", res.Trades)
	}
	// 超跌单不看这条规则
	if res := run(110, true); len(res.Trades) == 0 || res.Trades[0].ReasonCode != ReasonRangeOversold ||
		(len(res.Trades) > 1 && res.Trades[1].ReasonCode == ReasonRangePatternTP) {
		t.Errorf("超跌单不应因形态卖出: %+v", res.Trades)
	}
}

func TestRangeExitIgnoresMACD(t *testing.T) {
	// 持仓后 MACD 死叉且柱为负，但 EMA 没有死叉：不卖
	c, ind := rangeFlat(5)
	ind.EMAShort = []float64{99, 101, 101, 101, 101}
	ind.Delta = []float64{1, 1, 1, -1, -1}
	ind.MACD = []float64{2, 2, 2, 0, 0}
	ind.Signal = fill(5, 1)
	if res := runRange(c, ind); len(res.Trades) != 1 || !res.Summary.Holding {
		t.Errorf("EMA 未死叉时不应卖出: %+v", res.Trades)
	}
}

func TestCalcRangeEMAMACDIndicators(t *testing.T) {
	candles := make([]Candle, 700)
	for i := range candles {
		// 叠加短周期波动：平滑长波的 EMA 金叉总早于慢速 MACD 柱翻正，不会产生买入
		p := 100 + 15*math.Sin(float64(i)/20) + 5*math.Sin(float64(i)/3) + float64(i)*0.05
		candles[i] = Candle{Time: int64(i), Open: p, High: p + 1, Low: p - 1, Close: p, Volume: 10}
	}
	ind := CalcRangeEMAMACDIndicators(candles)
	// EMA104 在下标 103 成形，信号线以之后 36 个 MACD 值的均值起算 → 下标 138 起柱有效
	if math.IsNaN(ind.Delta[138]) || !math.IsNaN(ind.Delta[137]) {
		t.Errorf("MACD 柱有效起点错误: %v %v", ind.Delta[137], ind.Delta[138])
	}
	if math.IsNaN(ind.EMAShort[4]) || !math.IsNaN(ind.EMAShort[3]) || math.IsNaN(ind.EMALong[19]) ||
		math.IsNaN(ind.EMATrend[59]) || !math.IsNaN(ind.EMATrend[58]) {
		t.Error("EMA 有效起点错误")
	}
	if math.Abs(ind.BBUpper[50]-ind.BBBasis[50]-(ind.BBBasis[50]-ind.BBLower[50])) > 1e-9 {
		t.Error("布林带应对称")
	}

	res := Backtest(RangeEMAMACD{}, candles, 300, 1000, Params{FeeRate: DefaultFeeRate})
	if len(res.Trades) == 0 {
		t.Fatal("长短周期叠加的行情应产生交易")
	}
	for i := 1; i < len(res.Trades); i++ {
		if res.Trades[i].Action == res.Trades[i-1].Action {
			t.Fatalf("买卖应交替: %+v", res.Trades)
		}
	}
}

func TestBBSqueeze(t *testing.T) {
	// 宽度依次为 0.4、0.2、0.6、0.6：第1根在前2根里最窄（分位 0.5），之后几天都取近期最小分位
	upper := []float64{120, 110, 130, 130}
	lower := []float64{80, 90, 70, 70}
	basis := fill(4, 100)
	got := bbSqueeze(upper, lower, basis)
	want := []float64{1, 0.5, 0.5, 0.5}
	for i := range want {
		if math.Abs(got[i]-want[i]) > eps {
			t.Fatalf("bbSqueeze = %v, want %v", got, want)
		}
	}
	// 中轨无效时为 NaN
	if got := bbSqueeze([]float64{nan}, []float64{nan}, []float64{nan}); !math.IsNaN(got[0]) {
		t.Errorf("无效宽度应为 NaN: %v", got)
	}
}

// 趋势单缩量提醒：只改买入原因的文字，不影响是否买入
func TestRangeThinVolumeTip(t *testing.T) {
	const cross = rangeVolDays + rangeVolBase - 1 // 金叉当天，历史刚好够算
	run := func(at int, base, recent float64) Trade {
		t.Helper()
		c, ind := rangeFlat(at + 3)
		ind.Delta = fill(at+3, 1)
		for i := range c {
			c[i].Volume = base
			if i < at {
				ind.EMAShort[i] = 99
			}
			if i > at-rangeVolDays && i <= at {
				c[i].Volume = recent
			}
		}
		c[at+1].Volume = 0.01 // 信号之后的成交量不应被用到
		res := runRange(c, ind)
		if len(res.Trades) != 1 || res.Trades[0].ReasonCode != ReasonRangeEMACrossUp || res.Trades[0].Time != int64(at+1) {
			t.Fatalf("提醒不应影响买入: %+v", res.Trades)
		}
		return res.Trades[0]
	}
	for _, tc := range []struct {
		name         string
		at           int
		base, recent float64
		want         string
	}{
		{"缩量", cross, 100, 67, "近 3 天均量只有之前 20 天的 67%"},
		{"刚好 80% 不提醒", cross, 100, 80, ""},
		{"接近 80% 不显示成 80%", cross, 1000, 799, "的 79%"},
		{"放量", cross, 100, 150, ""},
		{"历史不够", cross - 1, 100, 10, ""},
		{"没有成交量", cross, 0, 0, ""},
	} {
		got := run(tc.at, tc.base, tc.recent).Reason
		if strings.Contains(got, "缩量提醒") != (tc.want != "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: reason = %q", tc.name, got)
		}
	}
}
