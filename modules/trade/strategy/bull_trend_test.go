package strategy

import (
	"math"
	"testing"
)

// bullTrendFlat 构造 n 根价格为 100 的K线，及处于牛市阶段、站上 EMA20、EMA40 和 EMA60 的指标
func bullTrendFlat(n int) ([]Candle, RegimeIndicators) {
	c := make([]Candle, n)
	for i := range c {
		c[i] = Candle{Time: int64(i), Open: 100, High: 100, Low: 100, Close: 100, Volume: 1}
	}
	ind := RegimeIndicators{
		EMAFast: fill(n, 95), EMAMid: fill(n, 90), EMASlow: fill(n, 85), ADX: fill(n, 30),
		BarsSinceHigh: fill(n, 0), BarsSinceLow: fill(n, 0),
	}
	return c, ind
}

// runBullTrend ema40 缺省时全程为 92，即收盘一直在其上方
func runBullTrend(c []Candle, ind RegimeIndicators, ema40 ...float64) Result {
	if len(ema40) == 0 {
		ema40 = fill(len(c), 92)
	}
	return Simulate(&bullTrendEval{c: c, ind: ind, exitEMA: ema40}, c, 0, 1000, Params{})
}

func TestBullTrendSellsAfterThreeClosesBelowEMA40(t *testing.T) {
	c, ind := bullTrendFlat(8)
	ind.ADX = []float64{30, 20, 20, 20, 20, 20, 20, 20} // 只在第0根给出买入信号
	c[1].Open, c[6].Open = 102, 99
	// 第3、4、5根收盘低于 EMA40 → 第6根开盘卖出
	res := runBullTrend(c, ind, 92, 92, 92, 101, 101, 101, 101, 101)
	if len(res.Trades) != 2 {
		t.Fatalf("trades = %+v", res.Trades)
	}
	buy, sell := res.Trades[0], res.Trades[1]
	if buy.ReasonCode != ReasonBullTrendEntry || buy.Time != 1 || buy.Price != 102 {
		t.Errorf("buy = %+v", buy)
	}
	if sell.ReasonCode != ReasonBullTrendExit || sell.SignalTime != 5 || sell.Time != 6 || sell.Price != 99 || sell.Indicators["ema40"] != 101 {
		t.Errorf("sell = %+v", sell)
	}
}

func TestBullTrendHoldsWithoutThreeClosesBelowEMA40(t *testing.T) {
	cases := []struct {
		name  string
		ema40 []float64
	}{
		{"只低于 2 天就收回", []float64{92, 92, 101, 101, 92, 92, 92, 92}},
		{"中间收回后重新计数", []float64{92, 92, 101, 101, 92, 101, 101, 92}},
		{"恰好等于 EMA40 不算低于", []float64{92, 92, 101, 101, 100, 101, 101, 100}},
		{"EMA40 无效时不卖", fill(8, math.NaN())},
	}
	for _, tc := range cases {
		c, ind := bullTrendFlat(8)
		if res := runBullTrend(c, ind, tc.ema40...); len(res.Trades) != 1 || !res.Summary.Holding {
			t.Errorf("%s: 不应卖出 %+v", tc.name, res.Trades)
		}
	}

	// 已不再使用 EMA60：收盘一直低于 EMA60 但高于 EMA40 时继续持有
	c, ind := bullTrendFlat(8)
	ind.EMAMid = []float64{90, 101, 101, 101, 101, 101, 101, 101}
	if res := runBullTrend(c, ind); len(res.Trades) != 1 || !res.Summary.Holding {
		t.Errorf("低于 EMA60 但高于 EMA40 时不应卖出: %+v", res.Trades)
	}
}

func TestBullTrendEntryConditions(t *testing.T) {
	// 收盘不高于 EMA20：不买
	c, ind := bullTrendFlat(3)
	ind.EMAFast = fill(3, 100)
	if res := runBullTrend(c, ind); len(res.Trades) != 0 {
		t.Errorf("收盘未站上 EMA20 时不应买入: %+v", res.Trades)
	}
	// 不是牛市阶段（ADX 不足）：不买
	c, ind = bullTrendFlat(3)
	ind.ADX = fill(3, 20)
	if res := runBullTrend(c, ind); len(res.Trades) != 0 {
		t.Errorf("非牛市阶段不应买入: %+v", res.Trades)
	}
}

func TestBullTrendHoldsAboveEMA40AfterRegimeEnds(t *testing.T) {
	// 阶段转为震荡、跌破 EMA20，但没破 EMA40：继续持有
	c, ind := bullTrendFlat(5)
	ind.ADX = []float64{30, 20, 20, 20, 20}
	ind.EMAFast = []float64{95, 105, 105, 105, 105}
	if res := runBullTrend(c, ind); len(res.Trades) != 1 || !res.Summary.Holding {
		t.Errorf("未跌破 EMA40 不应卖出: %+v", res.Trades)
	}
}

// 策略本身不设止损（止损由引擎按 Params.StopRate 统一处理）：未设置时盘中大跌也不卖
func TestBullTrendNoIntradayStop(t *testing.T) {
	c, ind := bullTrendFlat(5)
	ind.ADX = []float64{30, 20, 20, 20, 20}
	c[2].Low = 50
	if res := runBullTrend(c, ind); len(res.Trades) != 1 || !res.Summary.Holding {
		t.Errorf("盘中下跌不应卖出: %+v", res.Trades)
	}
}
