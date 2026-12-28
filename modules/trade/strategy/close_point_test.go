package strategy

import (
	"slices"
	"testing"
)

// closeEval 指定每根K线的卖点；第 0、1 根指标还没成形
type closeEval struct {
	fakeEval
	points map[int][]Action
}

func (e *closeEval) Ready(i int) bool { return i >= 2 }
func (e *closeEval) ClosePoint(i int, short bool) Signal {
	want := closeAction(&Position{Short: short})
	if slices.Contains(e.points[i], want) {
		return Signal{want, "x", "x"}
	}
	return Signal{}
}

func TestClosePoints(t *testing.T) {
	c := make([]Candle, 8)
	for i := range c {
		c[i].Time = int64(i)
	}
	S, C := ActionSell, ActionCover
	ev := &closeEval{points: map[int][]Action{1: {S}, 2: {S}, 3: {S, C}, 4: {S}, 5: {C}, 7: {S}}}
	list := func(b Book, from int) (out []int) {
		for _, x := range ClosePoints(ev, b, c, from) {
			if x.Signal.Action == C {
				x.Index = -x.Index
			}
			out = append(out, x.Index)
		}
		return out
	}
	// 没有单子也标；真正平仓和待平仓的那天不重复
	long := Book{DirectionLong, Result{Trades: []Trade{{Action: S, SignalTime: 4, Time: 5}}, Pending: []PendingSignal{{Action: S, SignalTime: 7}}}}
	if got := list(long, 0); !slices.Equal(got, []int{2, 3}) {
		t.Errorf("多单 = %v", got)
	}
	if got := list(Book{Direction: DirectionShort}, 0); !slices.Equal(got, []int{-3, -5}) {
		t.Errorf("空单 = %v", got)
	}
	if got := list(Book{Direction: DirectionBoth}, 3); !slices.Equal(got, []int{3, -3, 4, -5, 7}) {
		t.Errorf("共用资金 = %v", got)
	}
	if got := ClosePoints(&fakeEval{}, long, c, 0); got != nil {
		t.Errorf("策略不支持时应为空: %v", got)
	}
}

func TestAutoRegimeClosePoint(t *testing.T) {
	n := 12
	c := make([]Candle, n)
	fill := func(v float64) []float64 { return slices.Repeat([]float64{v}, n) }
	for i := range c {
		c[i].Close = 110
	}
	for i := 3; i < 8; i++ {
		c[i].Close = 90 // 连续 5 天低于 EMA40(100)，第 5 根起满足
	}
	ema5 := fill(105)
	for i := 6; i < 9; i++ {
		ema5[i] = 95 // 第 6 根下穿，第 9 根上穿
	}
	run := func(ms []Market, only Market, codes ...ReasonCode) (sells, covers []int) {
		ind := regimeInd(ms...)
		e := &autoRegimeEval{c: c, ind: ind, only: only, codes: codes, subs: map[Market]Evaluator{
			MarketBull:  &bullTrendEval{c: c, ind: ind, exitEMA: fill(100)},
			MarketBear:  &bearTrendEval{c: c, ind: ind, exitEMA: fill(100)},
			MarketRange: &rangeEMAMACDEval{c: c, ind: RangeEMAMACDIndicators{EMAShort: ema5, EMALong: fill(100)}},
		}}
		for i := 1; i < n; i++ {
			if e.ClosePoint(i, false).Action == ActionSell {
				sells = append(sells, i)
			}
			if e.ClosePoint(i, true).Action == ActionCover {
				covers = append(covers, i)
			}
		}
		return sells, covers
	}
	check := func(name string, m, only Market, sells, covers []int, codes ...ReasonCode) {
		t.Helper()
		if s, v := run(slices.Repeat([]Market{m}, n), only, codes...); !slices.Equal(s, sells) || !slices.Equal(v, covers) {
			t.Errorf("%s: 卖 %v 平 %v", name, s, v)
		}
	}
	check("震荡市两类规则都看，连续满足只算第一天", MarketRange, "", []int{5, 6}, []int{2, 9, 10})
	check("牛市只看牛市单", MarketBull, "", []int{5}, nil)
	check("熊市只看熊市空单", MarketBear, "", nil, []int{2, 10})
	check("只看牛市单", MarketRange, "", []int{5}, nil, ReasonBullTrendEntry)
	check("只看趋势空单", MarketRange, "", nil, []int{9}, ReasonRangeShortCross)
	check("只看震荡市", MarketRange, MarketRange, []int{6}, []int{9})

	// 转熊、转牛只标转换的那天，之后不再标
	ms := slices.Repeat([]Market{MarketRange}, n)
	ms[10], ms[11] = MarketBear, MarketBear
	if s, _ := run(ms, ""); !slices.Equal(s, []int{5, 6, 10}) {
		t.Errorf("转熊: 卖 %v", s)
	}
	ms[10], ms[11] = MarketBull, MarketBull
	if _, v := run(ms, ""); !slices.Equal(v, []int{2, 9, 10}) {
		t.Errorf("转牛: 平 %v", v)
	}
}
