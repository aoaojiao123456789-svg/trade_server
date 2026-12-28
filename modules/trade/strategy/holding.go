package strategy

import (
	"fmt"
	"math"
	"slices"
)

// 实际持仓的跟踪：用户自己确认的买卖，成交价和时间与回测不同，但平仓规则完全相同。
// 这里只给出信号、当天的压力位和认错位、是否该平仓，不参与回测。

// Holding 一笔实际持仓
type Holding struct {
	Short       bool
	Code        ReasonCode // 开仓原因，决定用哪一类单子的平仓规则
	SignalIndex int        // 产生开仓信号的K线
	EntryIndex  int        // 成交所在的K线；当天还没收盘时等于K线总数
	EntryPrice  float64
	// FromOpen 开盘附近成交，成交当天的最高、最低价都算数；否则成交当天只看收盘，因为最高、最低价可能出现在成交之前
	FromOpen bool
}

// HoldingExit 按规则应当平仓的那一天
type HoldingExit struct {
	Index     int // 产生平仓信号（或触及止损）的K线
	Code      ReasonCode
	Reason    string
	FillIndex int     // 按规则成交的K线，等于K线总数表示下一天才成交
	Price     float64 // 按规则的成交价，还没成交时为 NaN
}

// HoldingTouch 盘中碰到压力位（空单为支撑位）但收盘没站住
type HoldingTouch struct {
	Index   int
	Extreme float64 // 当天最高价，空单为最低价
	Level   float64 // 当天的压力位
}

// HoldingStatus 持仓跟踪结果
type HoldingStatus struct {
	Exit  *HoldingExit  // 第一次该平仓的时间，之后不再继续判断；还不该平仓时为空
	Touch *HoldingTouch // 该平仓之前最近一次碰到压力位但没站住，没有时为空
}

// HoldingPlanner 能给出持仓期间每天的压力位和认错条件的策略实现此接口
type HoldingPlanner interface {
	HoldingLevels(i int, code ReasonCode, pos *Position) (EntryLevels, bool)
}

func (h Holding) dir() float64 {
	if h.Short {
		return -1
	}
	return 1
}

func (h Holding) position() *Position {
	return &Position{Short: h.Short, EntryIndex: h.EntryIndex, EntryPrice: h.EntryPrice, SignalIndex: h.SignalIndex}
}

// StopPrice 止损价
func (h Holding) StopPrice(stopRate float64) float64 { return h.EntryPrice * (1 - h.dir()*stopRate) }

// Levels 第 i 根K线收盘后的压力位和认错条件
func (h Holding) Levels(ev Evaluator, i int) (EntryLevels, bool) {
	if p, ok := ev.(HoldingPlanner); ok {
		return p.HoldingLevels(i, h.Code, h.position())
	}
	return EntryLevels{}, false
}

// TrackHolding 从成交那天起逐日检查，规则与 Simulate 相同：先看盘中止损，再看收盘平仓信号（次日开盘成交）
func TrackHolding(ev Evaluator, candles []Candle, h Holding, stopRate float64) HoldingStatus {
	var st HoldingStatus
	pos, dir, stop := h.position(), h.dir(), h.StopPrice(stopRate)
	for i := h.EntryIndex; i < len(candles); i++ {
		c := candles[i]
		open, best, worst := c.Open, c.High, c.Low
		if h.Short {
			best, worst = worst, best
		}
		if i == h.EntryIndex && !h.FromOpen {
			open, best, worst = h.EntryPrice, c.Close, c.Close
		}
		if stopRate > 0 && dir*(worst-stop) <= 0 {
			price := stop
			if dir*(open-stop) < 0 {
				price = open // 跳空越过止损价
			}
			st.Exit = &HoldingExit{Index: i, Code: ReasonStopLoss, FillIndex: i, Price: price,
				Reason: fmt.Sprintf("触及止损价 %.2f（离成交价 %s）", stop, percent(stopRate))}
			return st
		}
		if lv, ok := h.Levels(ev, i); ok && dir*(best-lv.Target) >= 0 && dir*(c.Close-lv.Target) < 0 {
			st.Touch = &HoldingTouch{Index: i, Extreme: best, Level: lv.Target}
		}
		if sig := ev.Exit(i, pos); sig.Action != ActionNone {
			st.Exit = &HoldingExit{Index: i, Code: sig.Code, Reason: sig.Reason, FillIndex: i + 1, Price: math.NaN()}
			if i+1 < len(candles) {
				st.Exit.Price = candles[i+1].Open
			}
			return st
		}
	}
	return st
}

// DailySignal 某天收盘出现的开仓信号，不管当时有没有持仓
type DailySignal struct {
	Index  int
	Signal Signal
	Plan   *Plan
}

// EntrySignals 从第 from 根K线起每天的开仓信号，多单、空单各看各的。
// ev 需是新 Prepare 的、没有用来判断过平仓，否则空单平仓后的暂停会影响这里
func EntrySignals(ev Evaluator, candles []Candle, from int, stopRate float64) []DailySignal {
	var out []DailySignal
	ready, _ := ev.(ReadyChecker)
	shorts, _ := ev.(ShortEvaluator)
	for i := max(from, 0); i < len(candles); i++ {
		if ready != nil && !ready.Ready(i) {
			continue
		}
		sigs := []Signal{ev.Entry(i)}
		if shorts != nil {
			sigs = append(sigs, shorts.EntryShort(i))
		}
		for _, sig := range sigs {
			if sig.Action != ActionNone {
				out = append(out, DailySignal{Index: i, Signal: sig, Plan: entryPlan(ev, i, sig, candles[i].Close, stopRate)})
			}
		}
	}
	return out
}

// Streaks 每个信号是同一类信号连续出现的第几天，从 1 开始，与 signals 一一对应
func Streaks(signals []DailySignal) []int {
	out := make([]int, len(signals))
	type run struct{ index, days int }
	last := map[ReasonCode]run{}
	for i, d := range signals {
		r := run{d.Index, 1}
		if p, ok := last[d.Signal.Code]; ok && p.index == d.Index-1 {
			r.days = p.days + 1
		}
		last[d.Signal.Code], out[i] = r, r.days
	}
	return out
}

// HeldSignal 回测持仓期间新出现的开仓信号：当时资金已占用，没有成交，只用来展示
type HeldSignal struct {
	DailySignal
	Days int // 持仓期间连续出现的天数
}

// HeldSignals 一本账持仓期间新出现的开仓信号，连续多天的只列第一天。
// signals 为 EntrySignals 的结果；产生平仓信号的当天不算持仓中，空单平仓后暂停开空的几天也不算
func HeldSignals(b Book, candles []Candle, signals []DailySignal) []HeldSignal {
	index := make(map[int64]int, len(candles))
	for i, c := range candles {
		index[c.Time] = i
	}
	held := make([]bool, len(candles))
	mark := func(from, to int) {
		for i := from; i < to; i++ {
			held[i] = true
		}
	}
	var pauses []*HoldingExit
	entry := -1
	for _, t := range b.Result.Trades {
		if t.Action.IsEntry() {
			entry = index[t.Time]
			continue
		}
		exit := index[t.SignalTime]
		mark(entry, exit)
		entry = -1
		pauses = append(pauses, &HoldingExit{Index: exit, Code: t.ReasonCode})
	}
	if entry >= 0 {
		end := len(candles)
		if slices.ContainsFunc(b.Result.Pending, func(p PendingSignal) bool { return !p.Action.IsEntry() }) {
			end-- // 最后一天已给出平仓信号
		}
		mark(entry, end)
	}

	var out []HeldSignal
	open := map[ReasonCode]int{} // 各类信号当前这一段在 out 中的位置
	streaks := Streaks(signals)
	for i, d := range signals {
		code, short := d.Signal.Code, d.Signal.Action == ActionShort
		if streaks[i] == 1 {
			delete(open, code)
		}
		if !held[d.Index] || short && b.Direction == DirectionLong || !short && b.Direction == DirectionShort ||
			short && slices.ContainsFunc(pauses, func(x *HoldingExit) bool { return x.PausesShort(d.Index) }) {
			delete(open, code)
			continue
		}
		if at, ok := open[code]; ok {
			out[at].Days++
		} else if streaks[i] == 1 {
			open[code] = len(out)
			out = append(out, HeldSignal{d, 1})
		}
	}
	return out
}

// followEval 只在第 at 根K线给出 sig 这一个开仓信号，平仓和止损沿用原策略
type followEval struct {
	Evaluator
	at  int
	sig Signal
}

func (e *followEval) Entry(i int) Signal {
	if i == e.at && e.sig.Action == ActionBuy {
		return e.sig
	}
	return Signal{}
}

func (e *followEval) EntryShort(i int) Signal {
	if i == e.at && e.sig.Action == ActionShort {
		return e.sig
	}
	return Signal{}
}

func (e *followEval) UpdateStops(i int, pos *Position) {
	if s, ok := e.Evaluator.(StopUpdater); ok {
		s.UpdateStops(i, pos)
	}
}

// FollowSignal 假设另有一笔钱单独跟了信号 d，按同样的平仓、止损、费用规则做这一笔的结果；只用来展示。
// ev 不能再拿去判断开仓：空单平仓后的暂停会留在里面
func FollowSignal(ev Evaluator, candles []Candle, d DailySignal, p Params) Result {
	p.Direction = DirectionBoth
	return Simulate(&followEval{ev, d.Index, d.Signal}, candles, d.Index, 1, p)
}

// PausesShort 空单按 exit 平仓后，第 i 根K线是否处于暂停开空的几天里
func (exit *HoldingExit) PausesShort(i int) bool {
	return exit != nil && exit.Code == ReasonShortEngulf && i >= exit.Index && i < exit.Index+shortEngulfPause
}

// HoldingLevels 由开仓的策略给出，阶段变了也不换
func (e *autoRegimeEval) HoldingLevels(i int, code ReasonCode, pos *Position) (EntryLevels, bool) {
	switch sub := e.subs[e.ind.Classify(pos.signalIndex())].(type) {
	case HoldingPlanner:
		return sub.HoldingLevels(i, code, pos)
	case Planner:
		return sub.EntryLevels(i, code)
	}
	return EntryLevels{}, false
}

// HoldingLevels 超跌单补充已持有天数，其余与开仓时相同
func (e *rangeEMAMACDEval) HoldingLevels(i int, code ReasonCode, pos *Position) (EntryLevels, bool) {
	lv, ok := e.EntryLevels(i, code)
	if code == ReasonRangeOversold || code == ReasonRangeOversoldPat {
		lv.Fail += fmt.Sprintf("（已持有 %d 天）", max(i-pos.EntryIndex, 0))
	}
	return lv, ok
}

// HoldingLevels 反弹从持仓以来的最低收盘算起
func (e *bearTrendEval) HoldingLevels(i int, code ReasonCode, pos *Position) (EntryLevels, bool) {
	lv, ok := e.EntryLevels(i, code)
	if ok {
		rebound := e.lowestClose(i, pos) + bearTrendReboundATR*e.ind.ATRPct[i]*e.c[i].Close
		lv.Fail = fmt.Sprintf("收盘反弹到约 %.2f（持仓以来最低收盘加 %.0f 倍 ATR），或连续 %d 天收盘高于 EMA%d（当天 %.2f）",
			rebound, bearTrendReboundATR, bullTrendExitDays, bullTrendExitEMA, e.exitEMA[i])
	}
	return lv, ok
}
