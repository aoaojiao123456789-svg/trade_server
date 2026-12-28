package strategy

import (
	"math"
	"testing"

	"github.com/TangSengDaoDao/TangSengDaoDaoServer/modules/trade/indicator"
)

// regimeInd 按阶段序列构造指标，每根K线的阶段由 Classify 判断得出
func regimeInd(ms ...Market) RegimeIndicators {
	n := len(ms)
	r := RegimeIndicators{
		EMAFast: fill(n, 100), EMAMid: fill(n, 100), EMASlow: fill(n, 100), ADX: fill(n, 30),
		BarsSinceHigh: fill(n, 0), BarsSinceLow: fill(n, 0),
		PlusDI: fill(n, 20), MinusDI: fill(n, 20), ATRPct: fill(n, 0.02), BBWidth: fill(n, 0.1),
	}
	for i, m := range ms {
		switch m {
		case MarketBull:
			r.EMAFast[i], r.EMASlow[i] = 110, 90
		case MarketBear:
			r.EMAFast[i], r.EMASlow[i] = 95, 110 // 与 EMA60 差 5%，在熊市空单允许的范围内
		case MarketUnknown:
			r.ADX[i] = nan
		}
	}
	return r
}

// stubEval 在指定K线给出买卖信号
type stubEval struct {
	code  ReasonCode
	entry map[int]bool
	exit  map[int]bool
}

func (s stubEval) Entry(i int) Signal {
	if s.entry[i] {
		return Signal{ActionBuy, s.code, "买"}
	}
	return Signal{}
}

func (s stubEval) Exit(i int, _ *Position) Signal {
	if s.exit[i] {
		return Signal{ActionSell, s.code, "卖"}
	}
	return Signal{}
}

func (s stubEval) Snapshot(int) map[string]float64 { return map[string]float64{} }

func runAuto(ind RegimeIndicators, bull, rng stubEval) Result {
	n := len(ind.ADX)
	c := make([]Candle, n)
	for i := range c {
		c[i] = Candle{Time: int64(i), Open: 100, High: 100, Low: 100, Close: 100, Volume: 1}
	}
	ev := &autoRegimeEval{c: c, ind: ind, subs: map[Market]Evaluator{MarketBull: bull, MarketRange: rng}}
	return Simulate(ev, c, 0, 1000, Params{})
}

func TestClassifyRegime(t *testing.T) {
	r := regimeInd(MarketBull, MarketBear, MarketRange, MarketUnknown)
	for i, want := range []Market{MarketBull, MarketBear, MarketRange, MarketUnknown} {
		if got := r.Classify(i); got != want {
			t.Errorf("Classify(%d) = %s, want %s", i, got, want)
		}
	}

	// 均线多头排列但 ADX 不足 → 震荡市
	r = regimeInd(MarketBull, MarketBear, MarketBull)
	r.ADX[0], r.ADX[1] = 24.9, 24.9
	if r.Classify(0) != MarketRange || r.Classify(1) != MarketRange {
		t.Errorf("ADX 不足时应为震荡市: %s %s", r.Classify(0), r.Classify(1))
	}
	// ADX 足够但均线缠绕（EMA20 > EMA60 < EMA120）→ 震荡市
	r.ADX[2] = 40
	r.EMAMid[2] = 80
	if r.Classify(2) != MarketRange {
		t.Errorf("均线缠绕时应为震荡市: %s", r.Classify(2))
	}

	// 均线和 ADX 仍是牛/熊，但已超过 10 天没有新高/新低 → 震荡市
	r = regimeInd(MarketBull, MarketBull, MarketBear, MarketBear)
	r.BarsSinceHigh[0], r.BarsSinceHigh[1] = 10, 11
	r.BarsSinceLow[2], r.BarsSinceLow[3] = 10, 11
	for i, want := range []Market{MarketBull, MarketRange, MarketBear, MarketRange} {
		if got := r.Classify(i); got != want {
			t.Errorf("距新高/新低: Classify(%d) = %s, want %s", i, got, want)
		}
	}
}

func TestBarsSinceExtreme(t *testing.T) {
	got := barsSinceExtreme([]float64{5, 3, 4, 8, 6, 7}, 3, func(v, best float64) bool { return v < best })
	want := []float64{0, 0, 1, 2, 2, 1}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("barsSinceExtreme = %v, want %v", got, want)
		}
	}
}

func TestAutoEntryDispatchesByRegime(t *testing.T) {
	all := map[int]bool{0: true, 1: true, 2: true, 3: true}
	cases := []struct {
		market Market
		code   ReasonCode
		trades int
	}{
		{MarketBull, "bull", 1},
		{MarketRange, "range", 1},
		{MarketBear, "", 0},
		{MarketUnknown, "", 0},
	}
	for _, tc := range cases {
		res := runAuto(regimeInd(tc.market, tc.market, tc.market),
			stubEval{code: "bull", entry: all}, stubEval{code: "range", entry: all})
		if len(res.Trades) != tc.trades {
			t.Errorf("%s: trades = %+v", tc.market, res.Trades)
			continue
		}
		if tc.trades > 0 && res.Trades[0].ReasonCode != tc.code {
			t.Errorf("%s: 买入应由对应策略发出: %+v", tc.market, res.Trades[0])
		}
	}
}

func TestAutoEntryMarketFilter(t *testing.T) {
	// 依次为震荡市、牛市、熊市，每天都有开仓信号；只在选中的阶段开仓
	n := 6
	all := map[int]bool{}
	for i := 0; i < n; i++ {
		all[i] = true
	}
	ind := regimeInd(MarketRange, MarketRange, MarketBull, MarketBull, MarketBear, MarketBear)
	for _, tc := range []struct {
		only  Market
		code  ReasonCode
		entry int64 // 成交时间
	}{{"", "range", 1}, {MarketRange, "range", 1}, {MarketBull, "bull", 3}, {MarketBear, "bear", 5}} {
		c := bars(100, 100, 100, 100, 100, 100)
		ev := &autoRegimeEval{c: c, ind: ind, only: tc.only, subs: map[Market]Evaluator{
			MarketRange: stubEval{code: "range", entry: all}, MarketBull: stubEval{code: "bull", entry: all}, MarketBear: stubEval{code: "bear", entry: all}}}
		res := Simulate(ev, c, 0, 1000, Params{})
		if len(res.Trades) == 0 || res.Trades[0].ReasonCode != tc.code || res.Trades[0].Time != tc.entry {
			t.Errorf("only=%q: trades = %+v", tc.only, res.Trades)
		}
		// 选中牛市时，转入熊市仍按原规则清仓
		if tc.only == MarketBull && (len(res.Trades) != 2 || res.Trades[1].ReasonCode != ReasonRegimeBear) {
			t.Errorf("转入熊市应清仓: %+v", res.Trades)
		}
	}

	// 规则说明只列该阶段用到的
	for m, want := range map[Market][2]bool{"": {true, true}, MarketBull: {true, false}, MarketRange: {true, true}, MarketBear: {false, true}} {
		r := AutoRegime{}.Rules(Params{EntryMarket: m})
		if r.Has(DirectionLong) != want[0] || r.Has(DirectionShort) != want[1] {
			t.Errorf("%q: rules = %+v", m, r)
		}
		if m != "" && (len(r.Groups) != 1 || r.Groups[0].Market != m) {
			t.Errorf("%q: 应只列该阶段: %+v", m, r.Groups)
		}
		// 没有某个方向的单子时，不列只与该方向有关的规则
		for _, c := range r.Common {
			if c.Side != DirectionBoth && !r.Has(c.Side) {
				t.Errorf("%q: 不应列出 %+v", m, c)
			}
		}
	}
}

func TestAutoExitByOwnerAfterRegimeChange(t *testing.T) {
	// 第0根震荡市买入，第2根转牛市：牛市策略的卖出信号不应影响，第3根震荡市策略卖出
	res := runAuto(regimeInd(MarketRange, MarketRange, MarketBull, MarketBull, MarketBull),
		stubEval{code: "bull", exit: map[int]bool{2: true}},
		stubEval{code: "range", entry: map[int]bool{0: true}, exit: map[int]bool{3: true}})
	if len(res.Trades) != 2 || res.Trades[1].ReasonCode != "range" || res.Trades[1].Time != 4 {
		t.Fatalf("trades = %+v", res.Trades)
	}
	if res.Trades[1].Reason != "[牛市阶段] 卖" {
		t.Errorf("reason = %q", res.Trades[1].Reason)
	}
}

func TestClassifyBearWithoutEMA120Order(t *testing.T) {
	// 暴涨后的大跌：EMA20 < EMA60，但 EMA60 仍高于 EMA120，也应判为熊市
	r := regimeInd(MarketBear)
	r.EMASlow[0] = 80
	if got := r.Classify(0); got != MarketBear {
		t.Errorf("Classify = %s, want bear", got)
	}
}

// readyStub 第 from 根起指标才有效
type readyStub struct {
	stubEval
	from int
}

func (s readyStub) Ready(i int) bool { return i >= s.from }

func TestAutoWaitsUntilReady(t *testing.T) {
	all := map[int]bool{0: true, 1: true, 2: true, 3: true}
	ind := regimeInd(MarketUnknown, MarketRange, MarketRange, MarketRange)
	n := len(ind.ADX)
	c := make([]Candle, n)
	for i := range c {
		c[i] = Candle{Time: int64(i), Open: 100, High: 100, Low: 100, Close: 100, Volume: 1}
	}
	ev := &autoRegimeEval{c: c, ind: ind, subs: map[Market]Evaluator{
		MarketBull: stubEval{code: "bull"}, MarketRange: readyStub{stubEval{code: "range", entry: all}, 2},
	}}
	res := Simulate(ev, c, 0, 1000, Params{})
	// 第0根阶段未知，第1根震荡市策略指标未就绪，第2根才买入
	if len(res.Trades) != 1 || res.Trades[0].SignalTime != 2 {
		t.Errorf("trades = %+v", res.Trades)
	}
}

func TestAutoLiquidatesOnBear(t *testing.T) {
	res := runAuto(regimeInd(MarketBull, MarketBull, MarketBear, MarketBear),
		stubEval{code: "bull", entry: map[int]bool{0: true}}, stubEval{code: "range"})
	if len(res.Trades) != 2 || res.Trades[1].ReasonCode != ReasonRegimeBear || res.Trades[1].Time != 3 {
		t.Fatalf("trades = %+v", res.Trades)
	}
}

func TestRegimeSegments(t *testing.T) {
	candles := make([]Candle, 500)
	for i := range candles {
		// 先涨后跌再横盘
		p := 100 + float64(i)
		if i >= 200 {
			p = 300 - 1.5*float64(i-200)
		}
		if i >= 350 {
			p = 75 + 3*math.Sin(float64(i))
		}
		candles[i] = Candle{Time: int64(i), Open: p, High: p + 1, Low: p - 1, Close: p, Volume: 1}
	}
	segments := RegimeSegments(candles, 0)
	if segments[0].Market != MarketUnknown || segments[0].StartIndex != 0 {
		t.Fatalf("开头数据不足: %+v", segments[0])
	}
	seen := map[Market]bool{}
	next := 0
	for _, s := range segments {
		if s.StartIndex != next || s.EndIndex < s.StartIndex {
			t.Fatalf("分段应连续: %+v", segments)
		}
		next = s.EndIndex + 1
		seen[s.Market] = true
	}
	if next != len(candles) {
		t.Fatalf("分段应覆盖全部K线: %+v", segments)
	}
	if !seen[MarketBull] || !seen[MarketBear] || !seen[MarketRange] {
		t.Errorf("应识别出三个阶段: %+v", segments)
	}
	if got := RegimeSegments(candles, 400); got[0].StartIndex != 400 {
		t.Errorf("应从 start 开始切分: %+v", got[0])
	}
}

func TestAutoRegimeBacktest(t *testing.T) {
	candles := make([]Candle, 800)
	for i := range candles {
		p := 100 + 15*math.Sin(float64(i)/20) + 5*math.Sin(float64(i)/3) + float64(i)*0.05
		candles[i] = Candle{Time: int64(i), Open: p, High: p + 1, Low: p - 1, Close: p, Volume: 10}
	}
	res := Backtest(AutoRegime{}, candles, 300, 1000, Params{FeeRate: DefaultFeeRate})
	if len(res.Trades) == 0 {
		t.Fatal("应产生交易")
	}
	info := AutoRegime{}.Info()
	for _, tr := range res.Trades {
		if _, ok := info.ReasonLabels[tr.ReasonCode]; !ok {
			t.Errorf("原因 %s 缺少中文标签", tr.ReasonCode)
		}
		for _, key := range []string{"ema40", "ema120", "adx", "ema5", "delta_slow", "k", "rsi"} {
			if _, ok := tr.Indicators[key]; !ok {
				t.Errorf("快照缺少 %s: %v", key, tr.Indicators)
			}
		}
	}
	if d, ok := res.Trades[0].Indicators["adx"]; !ok || d < 0 || d > 100 || indicator.IsValid(d) == false {
		t.Errorf("ADX 取值异常: %v", d)
	}
}
