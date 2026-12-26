package strategy

import "sort"

// Book 一本账：用自己的资金，自己复利。独立时只做一个方向，共用资金时多空都在这本账里
type Book struct {
	Direction Direction // long、short，共用资金时为 both
	Result    Result
}

// BacktestBooks 多单、空单各用自己的初始资金独立回测，互不影响：一边有持仓不妨碍另一边开仓，盈亏也不互相补充。
// 只跑 p.Direction 允许、且策略在 p 下有开仓规则的方向（如只看熊市时没有多单，不把多单闲置的资金算进来）
func BacktestBooks(s Strategy, candles []Candle, startIndex int, longCapital, shortCapital float64, p Params) []Book {
	rules := s.Rules(p)
	var books []Book
	run := func(d Direction, capital float64, supported bool) {
		if p.Direction == d || (p.Direction == "" || p.Direction == DirectionBoth) && supported {
			q := p
			q.Direction = d
			books = append(books, Book{d, Backtest(s, candles, startIndex, capital, q)})
		}
	}
	run(DirectionLong, longCapital, rules.Has(DirectionLong))
	run(DirectionShort, shortCapital, rules.Has(DirectionShort))
	return books
}

// BacktestShared 多单、空单共用一笔资金轮流用，同时只持有一笔，盈利一起复利。
// 策略在 p 下只有一个方向的开仓规则时（如只看熊市），等同于该方向的独立账
func BacktestShared(s Strategy, candles []Candle, startIndex int, capital float64, p Params) []Book {
	if p.Direction == "" || p.Direction == DirectionBoth {
		p.Direction = DirectionBoth
		if rules := s.Rules(p); !rules.Has(DirectionLong) {
			p.Direction = DirectionShort
		} else if !rules.Has(DirectionShort) {
			p.Direction = DirectionLong
		}
	}
	return []Book{{p.Direction, Backtest(s, candles, startIndex, capital, p)}}
}

// MergeBooks 合并各本账：操作按成交时间排列，金额相加，收益率按合计的初始资金计算
func MergeBooks(books []Book) Result {
	if len(books) == 1 {
		return books[0].Result
	}
	res := Result{Trades: []Trade{}}
	s := &res.Summary
	held := 0.0 // 未平仓部分投入的资金
	for _, b := range books {
		res.Trades = append(res.Trades, b.Result.Trades...)
		res.Pending = append(res.Pending, b.Result.Pending...)
		x := b.Result.Summary
		s.FeeRate, s.ShortRate, s.FundingRate = x.FeeRate, x.ShortRate, x.FundingRate
		s.InitialCapital += x.InitialCapital
		s.TotalFee += x.TotalFee
		s.TotalInterest += x.TotalInterest
		s.TotalFunding += x.TotalFunding
		s.FinalCapital += x.FinalCapital
		s.TotalProfit += x.TotalProfit
		s.TradeCount += x.TradeCount
		s.WinCount += x.WinCount
		s.FloatingProfit += x.FloatingProfit
		s.Equity += x.Equity
		if x.Holding {
			s.Holding = true
			held += x.FinalCapital // 持仓时 FinalCapital 即开仓投入的资金
		}
	}
	sort.SliceStable(res.Trades, func(i, j int) bool { return res.Trades[i].Time < res.Trades[j].Time })
	if s.InitialCapital > 0 {
		s.TotalReturnRate = s.FinalCapital/s.InitialCapital - 1
		s.EquityReturnRate = s.Equity/s.InitialCapital - 1
	}
	if s.TradeCount > 0 {
		s.WinRate = float64(s.WinCount) / float64(s.TradeCount)
	}
	if held > 0 {
		s.FloatingProfitRate = s.FloatingProfit / held
	}
	return res
}
