package strategy

import (
	"math"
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
func TestPausesShort(t *testing.T) {
	x := &HoldingExit{Index: 10, Code: ReasonShortEngulf}
	if x.PausesShort(9) || !x.PausesShort(10) || !x.PausesShort(19) || x.PausesShort(20) {
		t.Error("应暂停第 10～19 根")
	}
	if (*HoldingExit)(nil).PausesShort(1) || (&HoldingExit{Index: 10, Code: ReasonStopLoss}).PausesShort(10) {
		t.Error("其他平仓原因不暂停")
	}
}
