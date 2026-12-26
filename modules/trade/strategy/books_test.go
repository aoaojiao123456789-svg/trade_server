package strategy

import "testing"

// bookStrategy 第0根同时给出多、空信号，多单第2根平仓，空单一直持有
type bookStrategy struct{ AutoRegime }

func (bookStrategy) Prepare(_ []Candle, p Params) Evaluator {
	ev := &shortEval{shorts: map[int]bool{0: true}, fakeEval: fakeEval{entries: map[int]bool{0: true}}}
	if p.Direction == DirectionLong {
		ev.exits = map[int]bool{2: true}
	}
	return ev
}

func TestBacktestBooksIndependent(t *testing.T) {
	c := bars(100, 100, 110, 120, 80)
	books := BacktestBooks(bookStrategy{}, c, 0, 1000, 500, Params{Direction: DirectionBoth})
	if len(books) != 2 || books[0].Direction != DirectionLong || books[1].Direction != DirectionShort {
		t.Fatalf("books = %+v", books)
	}
	// 多单 100 买、120 卖赚 200；空单同时持有，用自己的 500，跌到 80 浮盈 100
	long, short := books[0].Result.Summary, books[1].Result.Summary
	if !near(long.Equity, 1200) || long.Holding || !near(short.Equity, 600) || !short.Holding {
		t.Errorf("long = %+v short = %+v", long, short)
	}
	m := MergeBooks(books)
	s := m.Summary
	if !near(s.InitialCapital, 1500) || !near(s.Equity, 1800) || !near(s.EquityReturnRate, 0.2) || !near(s.FinalCapital, 1700) ||
		!near(s.TotalProfit, 200) || s.TradeCount != 1 || s.WinRate != 1 || !s.Holding || !near(s.FloatingProfit, 100) || !near(s.FloatingProfitRate, 0.2) {
		t.Errorf("summary = %+v", s)
	}
	if len(m.Trades) != 3 || m.Trades[0].Action != ActionBuy || m.Trades[1].Action != ActionShort || m.Trades[2].Action != ActionSell {
		t.Errorf("应按时间排列: %+v", m.Trades)
	}
}

func TestBacktestShared(t *testing.T) {
	c := bars(100, 100, 110, 120, 80)
	// 多单先占用资金，第0根的空单信号被跳过，全程只有一笔多单
	books := BacktestShared(bookStrategy{}, c, 0, 1000, Params{})
	if len(books) != 1 || books[0].Direction != DirectionBoth {
		t.Fatalf("books = %+v", books)
	}
	r := books[0].Result
	if r.Summary.InitialCapital != 1000 || len(r.Trades) == 0 || r.Trades[0].Action != ActionBuy {
		t.Fatalf("result = %+v", r)
	}
	for i, tr := range r.Trades {
		if tr.Action.IsEntry() != (i%2 == 0) {
			t.Errorf("同时只能持有一笔: %+v", r.Trades)
		}
	}
	for m, want := range map[Market]Direction{MarketBull: DirectionLong, MarketRange: DirectionBoth, MarketBear: DirectionShort} {
		if got := BacktestShared(bookStrategy{}, c, 0, 1000, Params{EntryMarket: m})[0].Direction; got != want {
			t.Errorf("%s: direction = %s, want %s", m, got, want)
		}
	}
	if got := BacktestShared(bookStrategy{}, c, 0, 1000, Params{Direction: DirectionShort})[0].Direction; got != DirectionShort {
		t.Errorf("只看空单: %s", got)
	}
}

func TestBacktestBooksSides(t *testing.T) {
	c := bars(100, 100, 100)
	for _, tc := range []struct {
		p    Params
		want []Direction
	}{
		{Params{}, []Direction{DirectionLong, DirectionShort}},
		{Params{Direction: DirectionLong}, []Direction{DirectionLong}},
		{Params{Direction: DirectionShort}, []Direction{DirectionShort}},
		{Params{Direction: DirectionBoth, EntryMarket: MarketBull}, []Direction{DirectionLong}},
		{Params{Direction: DirectionBoth, EntryMarket: MarketRange}, []Direction{DirectionLong, DirectionShort}},
		{Params{Direction: DirectionBoth, EntryMarket: MarketBear}, []Direction{DirectionShort}},
	} {
		books := BacktestBooks(bookStrategy{}, c, 0, 1000, 500, tc.p)
		ok := len(books) == len(tc.want)
		for i := 0; ok && i < len(books); i++ {
			ok = books[i].Direction == tc.want[i]
		}
		if !ok {
			t.Errorf("%+v: books = %+v, want %v", tc.p, books, tc.want)
		}
	}
}
