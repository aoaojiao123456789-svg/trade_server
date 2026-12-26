package strategy

import (
	"math"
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
