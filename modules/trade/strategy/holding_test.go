package strategy

import (
	"fmt"
	"math"
	"slices"
	"testing"
)

// holdEval 固定压力位，第 exitAt 根收盘给出平仓信号
type holdEval struct {
	shortEval
	target float64
	exitAt int
}

func (e *holdEval) HoldingLevels(int, ReasonCode, *Position) (EntryLevels, bool) {
	return EntryLevels{Target: e.target}, true
}
func (e *holdEval) Exit(i int, pos *Position) Signal {
	if i == e.exitAt {
		return Signal{ActionSell, "x", "x"}
	}
	return Signal{}
}

func TestTrackHolding(t *testing.T) {
	c := []Candle{
		{Open: 100, High: 101, Low: 99, Close: 100},
		{Open: 100, High: 120, Low: 80, Close: 100}, // 成交当天
		{Open: 100, High: 111, Low: 95, Close: 105}, // 碰到 110 没站住
		{Open: 105, High: 108, Low: 100, Close: 106},
	}
	h := Holding{SignalIndex: 0, EntryIndex: 1, EntryPrice: 100}
	st := TrackHolding(&holdEval{target: 110, exitAt: -1}, c, h, 0.1)
	if st.Exit != nil || st.Touch == nil || st.Touch.Index != 2 || st.Touch.Extreme != 111 {
		t.Errorf("盘中才买，当天最低价不应算止损: %+v", st)
	}
	h.FromOpen = true
	if st = TrackHolding(&holdEval{target: 110, exitAt: -1}, c, h, 0.1); st.Exit == nil || st.Exit.Index != 1 || st.Exit.Code != ReasonStopLoss || !near(st.Exit.Price, 90) {
		t.Errorf("开盘买入，当天跌破应止损: %+v", st.Exit)
	}
	short := Holding{Short: true, SignalIndex: 0, EntryIndex: 1, EntryPrice: 100}
	if st = TrackHolding(&holdEval{target: 96, exitAt: -1}, c, short, 0.1); st.Exit == nil || st.Exit.Index != 2 || !near(st.Exit.Price, 110) || st.Touch != nil {
		t.Errorf("空单涨 10%% 应止损: %+v", st.Exit)
	}
	h.FromOpen = false
	if st = TrackHolding(&holdEval{target: 200, exitAt: 2}, c, h, 0.1); st.Exit == nil || st.Exit.FillIndex != 3 || st.Exit.Price != 105 {
		t.Errorf("收盘信号应次日开盘成交: %+v", st.Exit)
	}
	if st = TrackHolding(&holdEval{target: 200, exitAt: 3}, c, h, 0.1); st.Exit == nil || !math.IsNaN(st.Exit.Price) {
		t.Errorf("最后一天的信号还没成交: %+v", st.Exit)
	}
	h.EntryIndex = 4 // 今天刚买，日线还没收盘
	if st = TrackHolding(&holdEval{target: 1, exitAt: 3}, c, h, 0.1); st.Exit != nil || st.Touch != nil {
		t.Errorf("当天未收盘不应有提醒: %+v", st)
	}
}

// 看涨吞没平空后暂停开空，暂停只影响平仓之后的几天
func daily(i int, a Action, code ReasonCode) DailySignal {
	return DailySignal{Index: i, Signal: Signal{Action: a, Code: code}}
}

func TestStreaks(t *testing.T) {
	sig := func(i int, code ReasonCode) DailySignal { return daily(i, ActionBuy, code) }
	got := Streaks([]DailySignal{sig(1, "a"), sig(2, "a"), sig(2, "b"), sig(3, "a"), sig(5, "a"), sig(5, "b")})
	if !slices.Equal(got, []int{1, 2, 1, 3, 1, 1}) {
		t.Errorf("streaks = %v", got)
	}
}

func TestHeldSignals(t *testing.T) {
	c := make([]Candle, 24)
	for i := range c {
		c[i].Time = int64(i)
	}
	tr := func(a Action, signal, fill int64, code ReasonCode) Trade {
		return Trade{Action: a, SignalTime: signal, Time: fill, ReasonCode: code}
	}
	list := func(b Book, s ...DailySignal) string {
		out := ""
		for _, h := range HeldSignals(b, c, s) {
			out += fmt.Sprintf("%d%s×%d ", h.Index, h.Signal.Code, h.Days)
		}
		return out
	}
	L, S := ActionBuy, ActionShort

	// 第 1 根信号、第 2 根成交，第 8 根出平仓信号；第 12 根成交后一直持有
	long := Book{DirectionLong, Result{Trades: []Trade{tr(L, 1, 2, "a"), tr(ActionSell, 8, 9, "x"), tr(L, 11, 12, "a")}}}
	got := list(long,
		daily(1, L, "a"), daily(2, L, "a"), // 开仓那个信号的延续，不算新的
		daily(4, S, "s"),                                     // 另一个方向，不属于这本账
		daily(4, L, "a"), daily(5, L, "a"), daily(5, L, "b"), // 连续两天算一次；另一类单独算
		daily(7, L, "a"), daily(8, L, "a"), // 第 8 根已给出平仓信号，不算
		daily(10, L, "a"), // 空仓
		daily(23, L, "b"),
	)
	if got != "4a×2 5b×1 7a×1 23b×1 " {
		t.Errorf("多单账 = %s", got)
	}
	long.Result.Pending = []PendingSignal{{Action: ActionSell}}
	if got := list(long, daily(22, L, "a"), daily(23, L, "b")); got != "22a×1 " {
		t.Errorf("最后一天已给出平仓信号 = %s", got)
	}

	// 共用资金：持有多单时空单信号也没有成交；看涨吞没平空后暂停期内的空单信号不算
	both := Book{DirectionBoth, Result{Trades: []Trade{tr(S, 1, 2, "s"), tr(ActionCover, 5, 6, ReasonShortEngulf), tr(L, 6, 7, "a")}}}
	if got := list(both, daily(8, S, "s"), daily(5+shortEngulfPause+1, S, "s")); got != fmt.Sprintf("%ds×1 ", 6+shortEngulfPause) {
		t.Errorf("共用资金 = %s", got)
	}
}

// 单独跟一个信号：次日开盘成交，止损和收盘平仓与回测一致，之后不再开仓
func TestFollowSignal(t *testing.T) {
	c := []Candle{
		{Time: 0, Open: 100, High: 101, Low: 99, Close: 100},
		{Time: 1, Open: 100, High: 105, Low: 95, Close: 100},
		{Time: 2, Open: 100, High: 104, Low: 96, Close: 102},
		{Time: 3, Open: 110, High: 112, Low: 85, Close: 90},
		{Time: 4, Open: 90, High: 95, Low: 85, Close: 90},
	}
	run := func(a Action, stop float64, exits ...int) Result {
		ev := &shortEval{fakeEval: fakeEval{exits: map[int]bool{}}, shorts: map[int]bool{1: true, 2: true, 3: true}}
		for _, i := range exits {
			ev.exits[i] = true
		}
		return FollowSignal(ev, c, daily(0, a, "a"), Params{FeeRate: 0.001, StopRate: stop, Direction: DirectionLong})
	}
	r := run(ActionBuy, 0.1, 2)
	if len(r.Trades) != 2 || r.Trades[0].Time != 1 || r.Trades[1].SignalTime != 2 || r.Trades[1].Price != 110 || !near(r.Trades[1].ProfitRate, 1.1*0.999*0.999-1) {
		t.Errorf("收盘平仓: %+v", r.Trades)
	}
	if r = run(ActionBuy, 0.1); len(r.Trades) != 2 || r.Trades[1].ReasonCode != ReasonStopLoss || r.Trades[1].Time != 3 || !near(r.Trades[1].Price, 90) {
		t.Errorf("止损: %+v", r.Trades)
	}
	if r = run(ActionShort, 0.1, 2); len(r.Trades) != 2 || r.Trades[1].Action != ActionCover || r.Trades[1].ProfitRate > -0.1 {
		t.Errorf("空单: %+v", r.Trades)
	}
	if r = run(ActionBuy, 0); len(r.Trades) != 1 || !r.Summary.Holding || len(r.Pending) != 0 {
		t.Errorf("还没到卖点: %+v", r)
	}
	if r = run(ActionBuy, 0, 4); len(r.Trades) != 1 || len(r.Pending) != 1 || r.Pending[0].Action != ActionSell {
		t.Errorf("最后一天才出平仓信号: %+v", r)
	}
}

func TestPausesShort(t *testing.T) {
	x := &HoldingExit{Index: 10, Code: ReasonShortEngulf}
	if x.PausesShort(9) || !x.PausesShort(10) || !x.PausesShort(19) || x.PausesShort(20) {
		t.Error("应暂停第 10～19 根")
	}
	if (*HoldingExit)(nil).PausesShort(1) || (&HoldingExit{Index: 10, Code: ReasonStopLoss}).PausesShort(10) {
		t.Error("其他平仓原因不暂停")
	}
}
