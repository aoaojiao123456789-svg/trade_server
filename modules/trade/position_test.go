package openapi

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/TangSengDaoDao/TangSengDaoDaoServer/modules/trade/strategy"
)

// backtestPairs 分别只做多、只做空的回测成交，两两一组；最后未平仓的不要
func backtestPairs(t *testing.T, klines []*Kline) [][2]*backtestTradeResp {
	t.Helper()
	var out [][2]*backtestTradeResp
	for _, d := range []strategy.Direction{strategy.DirectionLong, strategy.DirectionShort} {
		resp, err := RunBacktest(klines, 0, BacktestRequest{StrategyID: strategy.DefaultID, LongCapital: 1000, ShortCapital: 1000,
			FeeRate: strategy.DefaultFeeRate, StopLoss: strategy.DefaultStopRate, Direction: d})
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i+1 < len(resp.Trades); i += 2 {
			out = append(out, [2]*backtestTradeResp{resp.Trades[i], resp.Trades[i+1]})
		}
	}
	if len(out) < 4 {
		t.Fatalf("行情应产生多笔交易，只有 %d 笔", len(out))
	}
	return out
}

func positionOf(tr *backtestTradeResp) *Position {
	return &Position{ID: 1, Symbol: "BTCUSDT", Side: sideOf(tr.Action), Status: positionHolding, Code: string(tr.ReasonCode),
		SignalTime: tr.SignalTime, OpenTime: tr.Time, OpenPrice: tr.Price, Quantity: 1}
}

// 按回测的价格和时间买入，提醒平仓的日子、原因、价格必须与回测一致
func TestFollowMatchesBacktest(t *testing.T) {
	klines := sineKlines(800)
	book := newPositionBook("BTCUSDT", klines, nil)
	for _, pair := range backtestPairs(t, klines) {
		entry, exit := pair[0], pair[1]
		_, st, ok := book.follow(positionOf(entry))
		if !ok || st.Exit == nil {
			t.Fatalf("第 %d 天的持仓应提醒平仓", entry.Time/dayMillis)
		}
		if x := st.Exit; klines[x.Index].StartTime != exit.SignalTime || x.Code != exit.ReasonCode || x.Price != exit.Price || klines[x.FillIndex].StartTime != exit.Time {
			t.Errorf("提醒 %+v 与回测 %+v 不一致", x, exit)
		}
	}
}

// longCase 截到第一笔多单信号当天收盘的行情
func longCase(t *testing.T) (all []*Kline, cut int, entry, exit *backtestTradeResp) {
	t.Helper()
	all = sineKlines(800)
	for _, p := range backtestPairs(t, all) {
		if p[0].Action == strategy.ActionBuy {
			return all, int(p[0].SignalTime/dayMillis) + 1, p[0], p[1]
		}
	}
	t.Fatal("没有多单")
	return
}

func findSignal(v positionsResp, side string, time int64) *positionSignalResp {
	for i := range v.Signals {
		if s := &v.Signals[i]; s.Side == side && s.SignalTime == time {
			return s
		}
	}
	return nil
}

func TestSignalNeedsConfirm(t *testing.T) {
	all, cut, entry, _ := longCase(t)
	v := newPositionBook("BTCUSDT", all[:cut], nil).view()
	s := findSignal(v, "long", entry.SignalTime)
	if s == nil || s.Status != "pending" || s.NextOpen != nil || s.Code != entry.ReasonCode || s.Plan == nil {
		t.Fatalf("当天信号应待确认: %+v", s)
	}
	if len(v.Holding) != 0 {
		t.Error("没确认不算持仓")
	}
	v = newPositionBook("BTCUSDT", all[:cut+1], nil).view()
	if s = findSignal(v, "long", entry.SignalTime); s == nil || s.Status != "expired" || s.NextOpen == nil || *s.NextOpen != entry.Price {
		t.Fatalf("第二天收盘后应过期并给出次日开盘价: %+v", s)
	}
}

func TestPositionFlow(t *testing.T) {
	all, cut, entry, exit := longCase(t)
	end := int(exit.SignalTime/dayMillis) + 1
	now := all[len(all)-1].StartTime + dayMillis
	b := newPositionBook("BTCUSDT", all[:cut+1], nil)
	fail := func(name, want string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want 包含 %q", name, err, want)
		}
	}
	_, err := b.open("long", entry.SignalTime+dayMillis*1000, entry.Time, entry.Price, 1, now)
	fail("没有信号", "没有这个信号", err)
	_, err = b.open("long", entry.SignalTime, entry.SignalTime, entry.Price, 1, now)
	fail("早于收盘", "不能早于", err)
	_, err = b.open("long", entry.SignalTime, entry.Time, entry.Price*2, 1, now)
	fail("价格不对", "对不上", err)
	_, err = b.open("long", entry.SignalTime, entry.Time, entry.Price, 0, now)
	fail("没有数量", "数量", err)
	_, err = b.open("long", entry.SignalTime, entry.Time, math.NaN(), 1, now)
	fail("价格无效", "成交价", err)
	_, err = b.open("long", entry.SignalTime, entry.Time, entry.Price, 1, entry.SignalTime)
	fail("未来时间", "晚于现在", err)

	// 不做之后又买，沿用同一条记录
	p, err := b.skip("long", entry.SignalTime)
	if err != nil {
		t.Fatal(err)
	}
	p.ID = 7
	b = newPositionBook("BTCUSDT", all[:cut+1], []*Position{p})
	if s := findSignal(b.view(), "long", entry.SignalTime); s == nil || s.Status != positionSkipped || s.SkipID != 7 {
		t.Fatalf("应显示为不做: %+v", s)
	}
	if p, err = b.open("long", entry.SignalTime, entry.Time, entry.Price, 2, now); err != nil || p.ID != 7 || p.Status != positionHolding {
		t.Fatalf("open = %+v, %v", p, err)
	}

	_, err = newPositionBook("BTCUSDT", all[:cut+1], []*Position{p}).open("long", entry.SignalTime, entry.Time, entry.Price, 1, now)
	fail("重复确认", "已经记录过", err)

	b = newPositionBook("BTCUSDT", all[:end], []*Position{p})
	v := b.view()
	if len(v.Holding) != 1 || findSignal(v, "long", entry.SignalTime) != nil {
		t.Fatalf("应只显示为持仓: %+v", v)
	}
	h := v.Holding[0]
	if h.Levels == nil || h.Advice == nil || h.Advice.Time != exit.SignalTime || h.Advice.Price != nil {
		t.Errorf("应提醒平仓且尚未成交: %+v", h)
	}
	if want := 2*(h.Price-entry.Price) - 0.001*2*(h.Price+entry.Price); math.Abs(h.Profit-want) > 1e-9 {
		t.Errorf("profit = %v, want %v", h.Profit, want)
	}
	_, err = b.close(7, p.OpenTime, entry.Price, "", now)
	fail("平仓早于开仓", "必须晚于", err)
	_, err = b.close(8, exit.Time, exit.Price, "", now)
	fail("不存在", "不存在", err)
	if _, err = b.reopen(7); err == nil {
		t.Error("持仓中不能撤销平仓")
	}

	// 提前一天手动平仓：不再是持仓，并给出按规则的结果作对比
	early := all[end-2]
	b = newPositionBook("BTCUSDT", all[:end+1], []*Position{p})
	if p, err = b.close(7, early.StartTime+1, early.ClosePrice, " 差一点到上轨 ", now); err != nil {
		t.Fatal(err)
	}
	v = newPositionBook("BTCUSDT", all[:end+1], []*Position{p}).view()
	if len(v.Holding) != 0 || len(v.Closed) != 1 {
		t.Fatalf("应已平仓: %+v", v)
	}
	if c := v.Closed[0]; c.Note != "差一点到上轨" || c.Advice == nil || c.Advice.Price == nil || *c.Advice.Price != exit.Price || c.Levels != nil {
		t.Errorf("closed = %+v", c)
	}
	if v = newPositionBook("BTCUSDT", all[:end-1], []*Position{p}).view(); v.Closed[0].HoldRate == nil || v.Closed[0].Advice != nil {
		t.Errorf("规则还拿着时应给出到现在的收益率: %+v", v.Closed[0])
	}
	if p, err = b.reopen(7); err != nil || p.Status != positionHolding || p.CloseTime != 0 {
		t.Errorf("reopen = %+v, %v", p, err)
	}
}

// 有持仓时仍显示同方向的新信号并标明加仓；可以再记一笔，各自跟踪、合计分方向
func TestAddWhileHolding(t *testing.T) {
	all := sineKlines(800)
	now := all[len(all)-1].StartTime + dayMillis
	var first, second strategy.DailySignal
	var b *positionBook
	for n := 330; n <= len(all) && second.Index == 0; n++ { // 找一天有多单信号，且前几天也有过多单信号
		b = newPositionBook("BTCUSDT", all[:n], nil)
		first, second = strategy.DailySignal{}, strategy.DailySignal{}
		for _, d := range b.signals {
			if sideOf(d.Signal.Action) != "long" || d.Index < n-10 {
				continue
			}
			if d.Index == n-1 && first.Index > 0 {
				second = d
			} else if first.Index == 0 && d.Index < n-1 {
				first = d
			}
		}
	}
	if second.Index == 0 {
		t.Fatal("没有找到合适的行情")
	}
	cut := second.Index + 1
	k := all[first.Index+1]
	p1, err := b.open("long", all[first.Index].StartTime, k.StartTime, k.OpenPrice, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	p1.ID = 1
	b = newPositionBook("BTCUSDT", all[:cut], []*Position{p1})
	s := findSignal(b.view(), "long", all[second.Index].StartTime)
	if s == nil || !s.Adding || s.AddNote == "" || s.Streak < 1 {
		t.Fatalf("持仓时应显示为加仓信号: %+v", s)
	}
	k = all[cut]
	p2, err := newPositionBook("BTCUSDT", all[:cut+1], []*Position{p1}).open("long", s.SignalTime, k.StartTime, k.OpenPrice, 3, now)
	if err != nil {
		t.Fatalf("同方向应能再记一笔: %v", err)
	}
	p2.ID = 2
	short := &Position{ID: 3, Side: "short", Status: positionHolding, OpenPrice: 100, Quantity: 1, SignalTime: k.StartTime - dayMillis, OpenTime: k.StartTime, Code: string(strategy.ReasonBearTrendEntry)}
	v := newPositionBook("BTCUSDT", all[:cut+1], []*Position{p1, p2, short}).view()
	if len(v.Holding) != 3 || len(v.Totals) != 2 {
		t.Fatalf("holding = %+v, totals = %+v", v.Holding, v.Totals)
	}
	sum := v.Totals[0]
	avg := (p1.OpenPrice + 3*p2.OpenPrice) / 4
	if sum.Side != "long" || sum.Count != 2 || sum.Quantity != 4 || math.Abs(sum.AvgPrice-avg) > 1e-9 || math.Abs(sum.Profit-v.Holding[0].Profit-v.Holding[1].Profit) > 1e-9 {
		t.Errorf("多单合计 = %+v", sum)
	}
	if want := -0.1*sum.Cost - 0.001*1.9*sum.Cost; math.Abs(sum.StopProfit-want) > 1e-9 {
		t.Errorf("全部止损 = %v, want %v", sum.StopProfit, want)
	}
}

func TestAddNotesCoverAllSetups(t *testing.T) {
	s, _ := strategy.Get(strategy.DefaultID)
	for code := range s.Info().EntryTypes {
		if addNotes[code] == "" {
			t.Errorf("%s 缺少加仓时的历史表现", code)
		}
	}
}

func TestStreaks(t *testing.T) {
	sig := func(i int, code strategy.ReasonCode) strategy.DailySignal {
		return strategy.DailySignal{Index: i, Signal: strategy.Signal{Code: code}}
	}
	b := &positionBook{signals: []strategy.DailySignal{sig(1, "a"), sig(2, "a"), sig(2, "b"), sig(3, "a"), sig(5, "a"), sig(5, "b")}}
	if got := b.streaks(); !slices.Equal(got, []int{1, 2, 1, 3, 1, 1}) {
		t.Errorf("streaks = %v", got)
	}
}

func TestShortProfitIncludesFunding(t *testing.T) {
	p := &Position{Side: "short", OpenTime: 0, OpenPrice: 100, Quantity: 2}
	profit, rate, funding := p.profitAt(90, dayMillis)
	if math.Abs(funding-0.06) > 1e-9 || math.Abs(profit-(20-0.38+0.06)) > 1e-9 || math.Abs(rate-profit/200) > 1e-12 {
		t.Errorf("profit=%v rate=%v funding=%v", profit, rate, funding)
	}
}

func TestPositionsWithoutKlines(t *testing.T) {
	v := newPositionBook("BTCUSDT", nil, []*Position{{ID: 1, Status: positionHolding, Side: "long"}}).view()
	if v.AsOf != 0 || v.Signals == nil || v.Holding == nil || v.Closed == nil {
		t.Errorf("没有日线时应返回空列表: %+v", v)
	}
}
