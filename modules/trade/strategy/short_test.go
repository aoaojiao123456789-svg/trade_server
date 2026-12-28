package strategy

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/TangSengDaoDao/TangSengDaoDaoServer/modules/trade/indicator"
)

// shortEval 在 fakeEval 基础上支持开空；平仓按仓位方向给出信号
type shortEval struct {
	fakeEval
	shorts map[int]bool
}

func (s *shortEval) EntryShort(i int) Signal {
	if s.shorts[i] {
		return Signal{ActionShort, "sh", "short"}
	}
	return Signal{}
}

func (s *shortEval) Exit(i int, pos *Position) Signal {
	if !s.exits[i] {
		return Signal{}
	}
	return Signal{closeAction(pos), "x", "exit"}
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func actions(res Result) string {
	out := ""
	for _, t := range res.Trades {
		out += string(t.Action) + " "
	}
	return out
}

func TestShortProfit(t *testing.T) {
	ev := &shortEval{shorts: map[int]bool{0: true}, fakeEval: fakeEval{exits: map[int]bool{1: true}}}
	// 100 开空、80 平空：保证金 999 + 差价 9.99×20，再扣平仓手续费
	res := Simulate(ev, bars(100, 100, 80, 80), 0, 1000, Params{FeeRate: 0.001})
	if len(res.Trades) != 2 || res.Trades[0].Action != ActionShort || res.Trades[1].Action != ActionCover {
		t.Fatalf("trades = %+v", res.Trades)
	}
	want := 999 + 9.99*20 - 9.99*80*0.001
	if c := res.Trades[1]; !near(c.Amount, want) || !near(c.Profit, want-1000) || !near(c.ProfitRate, want/1000-1) {
		t.Errorf("cover = %+v, want amount %v", c, want)
	}
	// 上涨则亏损
	res = Simulate(ev, bars(100, 100, 120, 120), 0, 1000, Params{})
	if !near(res.Summary.TotalReturnRate, -0.2) || res.Summary.WinCount != 0 {
		t.Errorf("summary = %+v", res.Summary)
	}
	// 未平仓按最后收盘价估算
	res = Simulate(&shortEval{shorts: map[int]bool{0: true}}, bars(100, 100, 90), 0, 1000, Params{})
	if s := res.Summary; !s.Holding || !near(s.Equity, 1100) || !near(s.FloatingProfitRate, 0.1) {
		t.Errorf("summary = %+v", s)
	}
}

func TestShortInterest(t *testing.T) {
	p := Params{ShortRate: 0.365} // 每天 0.1%
	// 第1天开盘 100 开空 10 个，第1、2天收盘 100、90 各计一天，第3天开盘平仓不计
	ev := &shortEval{shorts: map[int]bool{0: true}, fakeEval: fakeEval{exits: map[int]bool{2: true}}}
	res := Simulate(ev, bars(100, 100, 90, 80), 0, 1000, p)
	want := 10 * (100 + 90) * 0.001
	if c := res.Trades[1]; !near(c.Interest, want) || !near(c.Profit, 200-want) || !near(res.Summary.TotalInterest, want) {
		t.Errorf("cover = %+v summary = %+v, want interest %v", c, res.Summary, want)
	}
	// 未平仓的利息计入浮动盈亏
	res = Simulate(&shortEval{shorts: map[int]bool{0: true}}, bars(100, 100, 90), 0, 1000, p)
	if s := res.Summary; !near(s.FloatingProfit, 100-want) || !near(s.TotalInterest, want) {
		t.Errorf("summary = %+v", s)
	}
	// 盘中止损当天按止损价计息
	c := bars(100, 100, 100)
	c[2].High = 111
	p.StopRate = 0.1
	res = Simulate(&shortEval{shorts: map[int]bool{0: true}}, c, 0, 1000, p)
	if want := 10 * (100 + 110) * 0.001; len(res.Trades) != 2 || !near(res.Trades[1].Interest, want) {
		t.Errorf("trades = %+v, want interest %v", res.Trades, want)
	}
	// 多单不计息
	res = Simulate(&fakeEval{entries: map[int]bool{0: true}, exits: map[int]bool{1: true}}, bars(100, 100, 100), 0, 1000, p)
	if res.Summary.TotalInterest != 0 || res.Trades[1].Profit != 0 {
		t.Errorf("多单不应计息: %+v", res.Summary)
	}
}

func TestShortFunding(t *testing.T) {
	short := func() Evaluator {
		return &shortEval{shorts: map[int]bool{0: true}, fakeEval: fakeEval{exits: map[int]bool{2: true}}}
	}
	// 每 8 小时 0.1%，每天 3 次：第1、2天收盘 100、90；正费率空单收钱，负费率付钱
	for _, rate := range []float64{0.001, -0.001} {
		want := 10 * (100 + 90) * 3 * rate
		res := Simulate(short(), bars(100, 100, 90, 80), 0, 1000, Params{FundingRate: rate})
		if c := res.Trades[1]; !near(c.Funding, want) || !near(c.Profit, 200+want) || !near(res.Summary.TotalFunding, want) {
			t.Errorf("rate %v: cover = %+v summary = %+v, want funding %v", rate, c, res.Summary, want)
		}
		// 未平仓的资金费计入浮动盈亏
		res = Simulate(short(), bars(100, 100, 90), 0, 1000, Params{FundingRate: rate})
		if s := res.Summary; !near(s.FloatingProfit, 100+want) {
			t.Errorf("rate %v: summary = %+v", rate, s)
		}
	}
	// 多单按现货，不计资金费
	res := Simulate(&fakeEval{entries: map[int]bool{0: true}, exits: map[int]bool{1: true}}, bars(100, 100, 100), 0, 1000, Params{FundingRate: 0.001})
	if res.Summary.TotalFunding != 0 || res.Trades[1].Profit != 0 {
		t.Errorf("多单不应计资金费: %+v", res.Summary)
	}
}

func TestStopRate(t *testing.T) {
	long := &fakeEval{entries: map[int]bool{0: true}}
	short := &shortEval{shorts: map[int]bool{0: true}}
	up, down := bars(100, 100, 100, 100), bars(100, 100, 100, 100)
	up[2].High, down[2].Low = 111, 89
	gapUp, gapDown := bars(100, 100, 130), bars(100, 100, 70)
	entryDay := bars(100, 100, 100)
	entryDay[1].Low = 85 // 买入当天就触及
	for _, tc := range []struct {
		name  string
		ev    Evaluator
		c     []Candle
		price float64
		day   int64
	}{
		{"多单跌10%", long, down, 90, 2},
		{"空单涨10%", short, up, 110, 2},
		{"多单跳空按开盘价", long, gapDown, 70, 2},
		{"空单跳空按开盘价", short, gapUp, 130, 2},
		{"买入当天触发", long, entryDay, 90, 1},
	} {
		res := Simulate(tc.ev, tc.c, 0, 1000, Params{StopRate: 0.1})
		if len(res.Trades) != 2 {
			t.Errorf("%s: trades = %+v", tc.name, res.Trades)
			continue
		}
		if x := res.Trades[1]; !near(x.Price, tc.price) || x.ReasonCode != ReasonStopLoss || x.Time != tc.day || x.SignalTime != tc.day {
			t.Errorf("%s: %+v", tc.name, x)
		}
	}
	// 反方向的波动、止损为 0 时都不触发
	if res := Simulate(short, down, 0, 1000, Params{StopRate: 0.1}); len(res.Trades) != 1 {
		t.Errorf("空单下跌不应止损: %+v", res.Trades)
	}
	if res := Simulate(long, down, 0, 1000, Params{}); len(res.Trades) != 1 {
		t.Errorf("未设置止损时不应触发: %+v", res.Trades)
	}
}

func TestShortLiquidation(t *testing.T) {
	ev := &shortEval{shorts: map[int]bool{0: true, 2: true, 3: true}}
	res := Simulate(ev, bars(100, 100, 250, 250, 250), 0, 1000, Params{FeeRate: 0.001})
	if len(res.Trades) != 2 || res.Trades[1].ReasonCode != ReasonLiquidation || res.Summary.Equity != 0 {
		t.Fatalf("亏光保证金后应爆仓且不再开仓: %+v %+v", res.Trades, res.Summary)
	}
}

func TestDirectionAndReversal(t *testing.T) {
	// 第0根做多，第2根平多同时开空，第4根平空同时做多
	newEval := func() Evaluator {
		return &shortEval{
			fakeEval: fakeEval{entries: map[int]bool{0: true, 4: true}, exits: map[int]bool{2: true, 4: true}},
			shorts:   map[int]bool{2: true},
		}
	}
	c := bars(100, 100, 100, 100, 100, 100)
	for dir, want := range map[Direction]string{
		"":             "buy sell short cover buy ",
		DirectionBoth:  "buy sell short cover buy ",
		DirectionLong:  "buy sell buy ",
		DirectionShort: "short cover ",
	} {
		if got := actions(Simulate(newEval(), c, 0, 1000, Params{Direction: dir})); got != want {
			t.Errorf("%q: %s, want %s", dir, got, want)
		}
	}
	// 反手的两笔在同一天成交；最后一根收盘时平仓、开仓两个信号都待执行
	res := Simulate(newEval(), c[:5], 0, 1000, Params{})
	if res.Trades[1].Time != 3 || res.Trades[2].Time != 3 {
		t.Errorf("trades = %+v", res.Trades)
	}
	if len(res.Pending) != 2 || res.Pending[0].Action != ActionCover || res.Pending[1].Action != ActionBuy {
		t.Errorf("pending = %+v", res.Pending)
	}
	// 平仓当天的同方向信号仍然忽略
	same := &fakeEval{entries: map[int]bool{0: true, 2: true}, exits: map[int]bool{2: true}}
	if got := actions(Simulate(same, bars(100, 100, 100, 100, 100), 0, 1000, Params{})); got != "buy sell " {
		t.Errorf("同方向不应立即再开: %s", got)
	}
}

func TestBearTrendRules(t *testing.T) {
	n := 8
	c, ema40 := bars(90, 90, 90, 90, 90, 90, 90, 90), fill(n, 95)
	ind := regimeInd(MarketRange, MarketBear, MarketRange, MarketRange, MarketRange, MarketRange, MarketRange, MarketRange)
	ind.EMAFast[1] = 95
	ind.ATRPct = fill(n, 0.1) // 波动大，不触发反弹离场，只测 EMA40
	// 第3、4根高于 EMA40 后收回，不平；第5～7根连续 3 天高于才平
	for _, i := range []int{3, 5, 6} {
		c[i].Close = 96
	}
	run := func() Result { return Simulate(&bearTrendEval{c: c, ind: ind, exitEMA: ema40}, c, 0, 1000, Params{}) }
	if res := run(); actions(res) != "short " || res.Trades[0].SignalTime != 1 {
		t.Fatalf("应在熊市阶段开空并持有: %+v", res.Trades)
	}
	c[7].Close = 96
	res := run()
	if len(res.Pending) != 1 || res.Pending[0].Code != ReasonBearTrendExit {
		t.Errorf("连续 3 天高于 EMA40 应平空: %+v", res.Pending)
	}
	c[1].Close = 95 // 未跌破 EMA20
	if res := run(); len(res.Trades) != 0 {
		t.Errorf("收盘未跌破 EMA20 不应开空: %+v", res.Trades)
	}
}

// EMA20 比 EMA60 低 6% 以上时不开空；已经开的空单不受影响
func TestBearTrendMaxGap(t *testing.T) {
	run := func(ema20 float64) Result {
		c, ind := bars(80, 80, 80, 80), regimeInd(MarketBear, MarketBear, MarketBear, MarketBear)
		ind.EMAMid, ind.EMAFast = fill(4, 100), []float64{ema20, 80.5, 80.5, 80.5} // 第1根起差距拉大到 19.5%
		ind.ATRPct = fill(4, 0.1)
		return Simulate(&bearTrendEval{c: c, ind: ind, exitEMA: fill(4, 200)}, c, 0, 1000, Params{})
	}
	if res := run(94.1); actions(res) != "short " || len(res.Pending) != 0 {
		t.Errorf("低 5.9%% 应开空，之后差距拉大也继续持有: %+v %+v", res.Trades, res.Pending)
	}
	if res := run(94); len(res.Trades) != 0 || len(res.Pending) != 0 {
		t.Errorf("低 6%% 不应开空: %+v %+v", res.Trades, res.Pending)
	}
}

func TestBearTrendRebound(t *testing.T) {
	// 第0根熊市开空，第1根 90 成交，第3根收盘 80 为最低；ATR 固定为收盘的 2%，EMA40 足够高不会触发
	run := func(atr float64, closes ...float64) Result {
		n := len(closes)
		c := bars(closes...)
		for i := range c {
			c[i].Open = 90
		}
		ind := regimeInd(MarketBear)
		for len(ind.ADX) < n {
			next := regimeInd(MarketRange)
			ind.EMAFast, ind.EMAMid, ind.EMASlow = append(ind.EMAFast, next.EMAFast[0]), append(ind.EMAMid, next.EMAMid[0]), append(ind.EMASlow, next.EMASlow[0])
			ind.ADX, ind.BarsSinceHigh, ind.BarsSinceLow = append(ind.ADX, 30), append(ind.BarsSinceHigh, 0), append(ind.BarsSinceLow, 0)
		}
		ind.EMAFast[0] = 95
		ind.ATRPct = fill(n, atr)
		return Simulate(&bearTrendEval{c: c, ind: ind, exitEMA: fill(n, 200)}, c, 0, 1000, Params{})
	}
	// 80 + 3×2%×收盘：收盘 85 时门槛 85.1，未到；86 时门槛 85.16，触发
	if res := run(0.02, 90, 90, 85, 80, 85); len(res.Trades) != 1 || len(res.Pending) != 0 {
		t.Errorf("反弹不足 3 倍 ATR 不应平空: %+v %+v", res.Trades, res.Pending)
	}
	if res := run(0.02, 90, 90, 85, 80, 86); len(res.Pending) != 1 || res.Pending[0].Code != ReasonBearTrendRebound {
		t.Errorf("反弹 3 倍 ATR 应平空: %+v", res.Pending)
	}
	// 开仓后没跌过：从开仓价 90 算起
	if res := run(0.02, 90, 92, 97); len(res.Pending) != 1 || res.Pending[0].Code != ReasonBearTrendRebound {
		t.Errorf("应从开仓价算反弹: %+v", res.Pending)
	}
	// 开仓前的低点不算；ATR 无效时不触发
	if res := run(0.02, 80, 90, 91); len(res.Trades) != 1 || len(res.Pending) != 0 {
		t.Errorf("开仓前的低点不应计入: %+v", res.Pending)
	}
	if res := run(math.NaN(), 90, 90, 80, 120); len(res.Pending) != 0 {
		t.Errorf("ATR 无效时不应触发: %+v", res.Pending)
	}
}

func rangeShortEval() *rangeEMAMACDEval {
	n := 10
	return &rangeEMAMACDEval{c: bars(100, 100, 100, 100, 100, 100, 100, 100, 100, 100), ind: RangeEMAMACDIndicators{
		EMAShort: fill(n, 90), EMALong: fill(n, 95), EMATrend: fill(n, 100), K: fill(n, 40), D: fill(n, 50),
		RSI: fill(n, 50), Delta: fill(n, -1), BBBasis: fill(n, 95), BBSqueeze: fill(n, 0.1),
	}}
}

func TestRangeShortTrend(t *testing.T) {
	newEval := func() *rangeEMAMACDEval {
		e := rangeShortEval()
		e.ind.EMAShort[0], e.ind.EMAShort[1] = 100, 100 // 第2根下穿
		return e
	}
	e := newEval()
	copy(e.ind.EMAShort[5:], fill(5, 96)) // 第5根上穿平仓
	res := Simulate(e, e.c, 0, 1000, Params{})
	if actions(res) != "short cover " || res.Trades[0].ReasonCode != ReasonRangeShortCross || res.Trades[0].SignalTime != 2 ||
		res.Trades[1].ReasonCode != ReasonRangeCoverCross || res.Trades[1].SignalTime != 5 {
		t.Fatalf("trades = %+v", res.Trades)
	}
	for name, f := range map[string]func(*rangeEMAMACDEval){
		"MACD柱为正": func(e *rangeEMAMACDEval) { e.ind.Delta[2] = 1 },
		"K>D":     func(e *rangeEMAMACDEval) { e.ind.K[2] = 60 },
		"布林未收窄":   func(e *rangeEMAMACDEval) { e.ind.BBSqueeze[2] = 0.5 },
	} {
		e := newEval()
		f(e)
		if res := Simulate(e, e.c, 0, 1000, Params{}); len(res.Trades) != 0 {
			t.Errorf("%s 时不应开空: %+v", name, res.Trades)
		}
	}
}

// 还没下穿，但明天收盘价不变就会下穿时提前开空
func TestRangeShortCrossNext(t *testing.T) {
	newEval := func(close float64) *rangeEMAMACDEval {
		e := rangeShortEval()
		copy(e.ind.EMAShort, fill(10, 100)) // 一直高于 EMA20(95)，收盘低于 81 时次日会下穿
		e.c[2].Close = close
		return e
	}
	res := Simulate(newEval(80.9), newEval(80.9).c, 0, 1000, Params{})
	if actions(res) != "short " || res.Trades[0].ReasonCode != ReasonRangeShortCross || res.Trades[0].SignalTime != 2 ||
		!strings.Contains(res.Trades[0].Reason, "即将下穿") {
		t.Errorf("应提前开空，没有真的下穿也不因此平仓: %+v", res.Trades)
	}
	if e := newEval(81.1); e.EntryShort(2).Action != ActionNone {
		t.Error("明天不会下穿时不应开空")
	}
	for name, f := range map[string]func(*rangeEMAMACDEval){
		"MACD柱为正":  func(e *rangeEMAMACDEval) { e.ind.Delta[2] = 1 },
		"K>D":      func(e *rangeEMAMACDEval) { e.ind.K[2] = 60 },
		"布林未收窄":    func(e *rangeEMAMACDEval) { e.ind.BBSqueeze[2] = 0.5 },
		"早已在下方":    func(e *rangeEMAMACDEval) { e.ind.EMAShort[1], e.ind.EMAShort[2] = 90, 90 },
		"EMA20 无效": func(e *rangeEMAMACDEval) { e.ind.EMALong[2] = math.NaN() },
	} {
		e := newEval(80)
		if f(e); e.EntryShort(2).Action != ActionNone {
			t.Errorf("%s 时不应开空", name)
		}
	}

	// 推算值须与真的多一根同价K线算出的 EMA 一致
	var closes []float64
	for i := range 60 {
		closes = append(closes, 100+10*math.Sin(float64(i)/6))
	}
	ema := indicator.PineEMA
	e := &rangeEMAMACDEval{c: bars(closes...), ind: RangeEMAMACDIndicators{EMAShort: ema(closes, 5), EMALong: ema(closes, 20)}}
	next := append(slices.Clone(closes), closes[59])
	short, long, _ := e.crossUnderNext(59)
	if !near(short, ema(next, 5)[60]) || !near(long, ema(next, 20)[60]) {
		t.Errorf("推算 = %v %v", short, long)
	}
}

// 超涨后转弱（超跌单的反向）不开空
func TestRangeNoOverboughtShort(t *testing.T) {
	e := rangeShortEval()
	e.ind.RSI[1], e.ind.RSI[2] = 70, 60
	e.c[2].Close = 99
	if res := Simulate(e, e.c, 0, 1000, Params{}); len(res.Trades) != 0 {
		t.Errorf("超涨转弱不应开空: %+v", res.Trades)
	}
}

func TestAutoShortEngulfCover(t *testing.T) {
	// 全程熊市且收盘低于 EMA20：第14根起可开空，第15根开盘 100 成交；第18根为看涨吞没，之后仍满足开空条件
	const n = 36
	run := func(price float64, edit func(c []Candle)) Result {
		c := make([]Candle, n)
		for i := range c {
			c[i] = Candle{Time: int64(i), Open: 100, High: 101, Low: 99, Close: 100, Volume: 1}
			if i > 15 {
				c[i] = Candle{Time: int64(i), Open: price, High: price + 1, Low: price - 1, Close: price, Volume: 1}
			}
		}
		c[17] = Candle{Time: 17, Open: price - 1, High: price, Low: price - 4, Close: price - 3, Volume: 1}
		c[18] = Candle{Time: 18, Open: price - 3, High: price + 1, Low: price - 4, Close: price, Volume: 1}
		if edit != nil {
			edit(c)
		}
		ms := make([]Market, n)
		for i := range ms {
			ms[i] = MarketBear
		}
		ind := regimeInd(ms...)
		ind.EMAFast, ind.EMAMid, ind.ATRPct = fill(n, 152), fill(n, 160), fill(n, 0.5)
		ev := &autoRegimeEval{c: c, ind: ind, subs: map[Market]Evaluator{
			MarketBull: stubEval{code: "bull"}, MarketRange: stubEval{code: "range"},
			MarketBear: &bearTrendEval{c: c, ind: ind, exitEMA: fill(n, 200)}}}
		return Simulate(ev, c, 14, 1000, Params{})
	}

	res := run(89, nil)
	if actions(res) != "short cover short " {
		t.Fatalf("trades = %+v", res.Trades)
	}
	if x := res.Trades[1]; x.ReasonCode != ReasonShortEngulf || x.SignalTime != 18 || x.Time != 19 {
		t.Errorf("浮盈超过 10%% 且出现看涨吞没应次日平仓: %+v", x)
	}
	// 第18根平仓信号后停 10 天，第28根才能再给出开空信号
	if x := res.Trades[2]; x.SignalTime != 28 || x.Time != 29 {
		t.Errorf("应歇 10 天后再开空: %+v", x)
	}
	if res := run(91, nil); actions(res) != "short " {
		t.Errorf("浮盈不到 10%% 时不应平仓: %+v", res.Trades)
	}
	// 只有长下影、没有吞没：不平
	if res := run(89, func(c []Candle) {
		c[17] = c[16]
		c[18] = Candle{Time: 18, Open: 89, High: 89.5, Low: 81, Close: 89, Volume: 1}
	}); actions(res) != "short " {
		t.Errorf("长下影不应触发平仓: %+v", res.Trades)
	}
	// 吞没同时带长下影也算
	if res := run(89, func(c []Candle) {
		c[17] = Candle{Time: 17, Open: 88.5, High: 89, Low: 86, Close: 87, Volume: 1}
		c[18] = Candle{Time: 18, Open: 87, High: 89, Low: 79, Close: 89, Volume: 1}
	}); actions(res) != "short cover short " {
		t.Errorf("带长下影的看涨吞没也应平仓: %+v", res.Trades)
	}
}

func TestAutoShortByRegime(t *testing.T) {
	ind := regimeInd(MarketBear, MarketBear, MarketBull, MarketBull)
	c := bars(80, 80, 80, 80)
	bear := &bearTrendEval{c: c, ind: ind, exitEMA: fill(4, 100)}
	ev := &autoRegimeEval{c: c, ind: ind, subs: map[Market]Evaluator{
		MarketBull: stubEval{code: "bull"}, MarketRange: stubEval{code: "range"}, MarketBear: bear,
	}}
	res := Simulate(ev, c, 0, 1000, Params{})
	if actions(res) != "short cover " || res.Trades[0].ReasonCode != ReasonBearTrendEntry || res.Trades[1].ReasonCode != ReasonRegimeBull {
		t.Errorf("熊市应开空、转入牛市应平空: %+v", res.Trades)
	}
	if res := Simulate(ev, c, 0, 1000, Params{Direction: DirectionLong}); len(res.Trades) != 0 {
		t.Errorf("只做多时不应开空: %+v", res.Trades)
	}
}
