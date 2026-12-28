package openapi

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/TangSengDaoDao/TangSengDaoDaoServer/modules/trade/strategy"
)

// 我的持仓：系统只给信号和提醒，买没买、卖没卖以用户确认为准，与回测互不影响

const (
	positionSignalDays = 30  // 列出最近这么多天的信号，过期的也可以补录
	positionStreakDays = 400 // 往前多算这么多天的信号，用来数同一类信号已连续几天
	positionRecentDays = 10  // 平仓后这么多天内又出现同方向信号时提醒
	positionPriceSlack = 0.02
	// 当天还没收盘、不知道高低价时，成交价离最近收盘价的最大偏差，只用来挡住输错的价格
	positionLiveSlack = 0.3
	fundingInterval   = 8 * int64(time.Hour/time.Millisecond)
	openWindow        = int64(time.Hour / time.Millisecond)
)

// addNotes 持仓时又出现的信号，历史上按各自规则平仓的表现，与空仓时出现的对比。
// 数据为 BTC 2017～2026 年、12 种日线收盘时间合计，连续多天的信号只算第一天；规则改动后需要重算
var addNotes = map[strategy.ReasonCode]string{
	strategy.ReasonBullTrendEntry:   "历史上持仓时再出现的只有约 31% 赚钱，多数是亏的，靠少数大行情拉高平均；空仓时出现的约 53%",
	strategy.ReasonRangeEMACrossUp:  "历史上持仓时再出现的平均是亏的：约 19% 赚钱，平均每笔 -1.6%；空仓时出现的约 44%、+6.3%",
	strategy.ReasonRangeOversold:    "历史上持仓时再出现的不比空仓时差：约 73% 赚钱，平均每笔 +3.9%；但次数很少，只能参考",
	strategy.ReasonRangeOversoldPat: "历史上持仓时再出现的不比空仓时差：约 62% 赚钱，平均每笔 +2.0%；但次数很少，只能参考",
	strategy.ReasonRangeBreakout:    "历史上持仓时没有再出现过这类信号，没有数据可参考",
	strategy.ReasonRangeShortCross:  "历史上持仓时再出现的约 43% 赚钱，平均每笔 +7.2%；但次数很少，只能参考",
	strategy.ReasonBearTrendEntry:   "历史上持仓时再出现的明显变差：约 39% 赚钱，平均每笔 +1.3%；空仓时出现的约 58%、+9.9%",
}

var errPositionMissing = errors.New("记录不存在")

type positionSignalResp struct {
	Side       string              `json:"side"`
	Code       strategy.ReasonCode `json:"code"`
	Reason     string              `json:"reason"`
	SignalTime int64               `json:"signal_time"`
	Plan       *strategy.Plan      `json:"plan"`
	Status     string              `json:"status"`    // pending 待确认 / expired 已过期 / skipped 不做
	SkipID     int64               `json:"skip_id"`   // 不做的记录，用于撤销
	NextOpen   *float64            `json:"next_open"` // 次日开盘价，补录时参考；次日还没收盘时为空
	Adding     bool                `json:"adding"`    // 该方向已有持仓，再做就是加仓
	AddNote    string              `json:"add_note"`  // 加仓时的历史表现，仅 adding 时有
	Streak     int                 `json:"streak"`    // 同一类信号连续出现的第几天，从 1 开始
	Tip        string              `json:"tip"`
}

type positionAdviceResp struct {
	Time   int64               `json:"time"` // 该平仓的那天
	Code   strategy.ReasonCode `json:"code"`
	Reason string              `json:"reason"`
	// 按规则平仓的结果；还没到成交那天时为空
	FillTime   *int64   `json:"fill_time"`
	Price      *float64 `json:"price"`
	ProfitRate *float64 `json:"profit_rate"`
}

type positionTouchResp struct {
	Time    int64   `json:"time"`
	Extreme float64 `json:"extreme"`
	Level   float64 `json:"level"`
}

type positionLevelsResp struct {
	Target     *float64 `json:"target"` // 当天的压力位，空单为支撑位；数据不足时为空
	TargetName string   `json:"target_name"`
	Fixed      bool     `json:"fixed"` // 到了就平仓；false 表示仅供参考
	Room       *float64 `json:"room"`  // 离压力位还差多少，负数为已越过
	Fail       string   `json:"fail"`
	StopPrice  float64  `json:"stop_price"`
	StopRoom   float64  `json:"stop_room"` // 离止损价还有多少
}

type positionResp struct {
	ID         int64               `json:"id"`
	Side       string              `json:"side"`
	Status     string              `json:"status"`
	Code       strategy.ReasonCode `json:"code"`
	Reason     string              `json:"reason"`
	SignalTime int64               `json:"signal_time"`
	OpenTime   int64               `json:"open_time"`
	OpenPrice  float64             `json:"open_price"`
	Quantity   float64             `json:"quantity"`
	CloseTime  int64               `json:"close_time"`
	ClosePrice float64             `json:"close_price"`
	Note       string              `json:"note"`
	Price      float64             `json:"price"`       // 持仓中为最近收盘价，已平仓为平仓价
	Profit     float64             `json:"profit"`      // 扣双边手续费，空单含估算的资金费
	ProfitRate float64             `json:"profit_rate"` // 占投入资金的比例
	Funding    float64             `json:"funding"`     // 空单估算的资金费，正数为收到
	Levels     *positionLevelsResp `json:"levels"`      // 仅持仓中
	Touch      *positionTouchResp  `json:"touch"`       // 仅持仓中
	Advice     *positionAdviceResp `json:"advice"`      // 按规则第一次该平仓的时间，还不该平时为空
	HoldRate   *float64            `json:"hold_rate"`   // 已平仓但按规则还拿着时，到最近收盘的收益率
}

// positionTotalResp 同方向各笔持仓的合计
type positionTotalResp struct {
	Side       string  `json:"side"`
	Count      int     `json:"count"`
	Quantity   float64 `json:"quantity"`
	AvgPrice   float64 `json:"avg_price"`
	Cost       float64 `json:"cost"`
	Profit     float64 `json:"profit"`
	ProfitRate float64 `json:"profit_rate"`
	StopProfit float64 `json:"stop_profit"` // 全部按各自止损价平仓的盈亏，通常为负
}

type positionsResp struct {
	Symbol       string                                     `json:"symbol"`
	AsOf         int64                                      `json:"as_of"` // 最近一根已收盘日线的开盘时间，0 为没有数据
	Close        float64                                    `json:"close"`
	StopLoss     float64                                    `json:"stop_loss"`
	FeeRate      float64                                    `json:"fee_rate"`
	Signals      []positionSignalResp                       `json:"signals"` // 新的在前
	Holding      []positionResp                             `json:"holding"` // 同方向可以有多笔，各自按自己的开仓价和规则跟踪
	Totals       []positionTotalResp                        `json:"totals"`  // 多单、空单分开合计，没有持仓的方向不列
	Closed       []positionResp                             `json:"closed"`  // 新的在前
	EntryTypes   map[strategy.ReasonCode]strategy.EntryType `json:"entry_types"`
	ReasonLabels map[strategy.ReasonCode]string             `json:"reason_labels"`
}

// positionBook 某交易对的日线、信号和用户的实际持仓
type positionBook struct {
	symbol    string
	candles   []strategy.Candle
	positions []*Position
	signals   []strategy.DailySignal
	track     strategy.Evaluator
}

func newPositionBook(symbol string, klines []*Kline, positions []*Position) *positionBook {
	b := &positionBook{symbol: symbol, candles: toCandles(klines), positions: positions}
	s, _ := strategy.Get(strategy.DefaultID)
	params := strategy.Params{Direction: strategy.DirectionBoth, StopRate: strategy.DefaultStopRate}
	b.track = s.Prepare(b.candles, params)
	// 判断信号与跟踪平仓各用一份，互不影响
	b.signals = strategy.EntrySignals(s.Prepare(b.candles, params), b.candles, len(b.candles)-positionSignalDays-positionStreakDays, strategy.DefaultStopRate)
	return b
}

func sideOf(a strategy.Action) string {
	if a == strategy.ActionShort {
		return string(strategy.DirectionShort)
	}
	return string(strategy.DirectionLong)
}

// index t 所在日线的下标；晚于最后一根时为日线总数，没有对应日线时为 -1
func (b *positionBook) index(t int64) int {
	if n := len(b.candles); n > 0 && t >= b.candles[n-1].Time+dayMillis {
		return n
	}
	for i := len(b.candles) - 1; i >= 0; i-- {
		if c := b.candles[i].Time; t >= c && t < c+dayMillis {
			return i
		}
	}
	return -1
}

// follow 用成交价和时间跟踪一笔持仓；对应的日线缺失时返回 false
func (b *positionBook) follow(p *Position) (strategy.Holding, strategy.HoldingStatus, bool) {
	sig, entry := b.index(p.SignalTime), b.index(p.OpenTime)
	if sig <= 0 || sig >= len(b.candles) || entry <= 0 {
		return strategy.Holding{}, strategy.HoldingStatus{}, false
	}
	h := strategy.Holding{
		Short: p.Side == string(strategy.DirectionShort), Code: strategy.ReasonCode(p.Code),
		SignalIndex: sig, EntryIndex: entry, EntryPrice: p.OpenPrice, FromOpen: p.OpenTime%dayMillis < openWindow,
	}
	return h, strategy.TrackHolding(b.track, b.candles, h, strategy.DefaultStopRate), true
}

// profitAt 按 price 在 t 平仓的净收益、收益率和估算的资金费
func (p *Position) profitAt(price float64, t int64) (profit, rate, funding float64) {
	cost := p.Quantity * p.OpenPrice
	fee := strategy.DefaultFeeRate * p.Quantity * (p.OpenPrice + price)
	profit = p.Quantity*(price-p.OpenPrice) - fee
	if p.Side == string(strategy.DirectionShort) {
		times := max(t/fundingInterval-p.OpenTime/fundingInterval, 0)
		funding = float64(times) * cost * strategy.DefaultFundingRate
		profit = p.Quantity*(p.OpenPrice-price) - fee + funding
	}
	if cost > 0 {
		rate = profit / cost
	}
	return profit, rate, funding
}

// view 页面需要的全部内容
func (b *positionBook) view() positionsResp {
	s, _ := strategy.Get(strategy.DefaultID)
	info := s.Info()
	for code, label := range strategy.EngineReasonLabels {
		info.ReasonLabels[code] = label
	}
	resp := positionsResp{
		Symbol: b.symbol, StopLoss: strategy.DefaultStopRate, FeeRate: strategy.DefaultFeeRate,
		Signals: []positionSignalResp{}, Holding: []positionResp{}, Totals: []positionTotalResp{}, Closed: []positionResp{},
		EntryTypes: info.EntryTypes, ReasonLabels: info.ReasonLabels,
	}
	n := len(b.candles)
	if n == 0 {
		return resp
	}
	last := b.candles[n-1]
	resp.AsOf, resp.Close = last.Time, last.Close

	var shortExits []*strategy.HoldingExit
	for _, p := range b.positions {
		if p.Status == positionSkipped {
			continue
		}
		h, st, ok := b.follow(p)
		if ok && h.Short {
			shortExits = append(shortExits, st.Exit)
		}
		r := b.toResp(p, h, st, ok)
		if p.Status == positionHolding {
			resp.Holding = append(resp.Holding, r)
		} else {
			resp.Closed = append(resp.Closed, r)
		}
	}
	slices.SortStableFunc(resp.Closed, func(x, y positionResp) int { return int(sign(y.CloseTime - x.CloseTime)) })
	resp.Signals = b.signalViews(shortExits)
	resp.Totals = b.totals()
	return resp
}

// totals 按方向合计持仓
func (b *positionBook) totals() []positionTotalResp {
	out := []positionTotalResp{}
	last := b.candles[len(b.candles)-1]
	for _, side := range []strategy.Direction{strategy.DirectionLong, strategy.DirectionShort} {
		t := positionTotalResp{Side: string(side)}
		for _, p := range b.positions {
			if p.Side != t.Side || p.Status != positionHolding {
				continue
			}
			h := strategy.Holding{Short: side == strategy.DirectionShort, EntryPrice: p.OpenPrice}
			profit, _, _ := p.profitAt(last.Close, last.Time+dayMillis)
			stop, _, _ := p.profitAt(h.StopPrice(strategy.DefaultStopRate), last.Time+dayMillis)
			t.Count++
			t.Quantity += p.Quantity
			t.Cost += p.Quantity * p.OpenPrice
			t.Profit += profit
			t.StopProfit += stop
		}
		if t.Count > 0 {
			t.AvgPrice, t.ProfitRate = t.Cost/t.Quantity, t.Profit/t.Cost
			out = append(out, t)
		}
	}
	return out
}

func sign(v int64) int64 { return min(max(v, -1), 1) }

func (b *positionBook) toResp(p *Position, h strategy.Holding, st strategy.HoldingStatus, tracked bool) positionResp {
	n := len(b.candles)
	last := b.candles[n-1]
	r := positionResp{
		ID: p.ID, Side: p.Side, Status: p.Status, Code: strategy.ReasonCode(p.Code), Reason: p.Reason, SignalTime: p.SignalTime,
		OpenTime: p.OpenTime, OpenPrice: p.OpenPrice, Quantity: p.Quantity, CloseTime: p.CloseTime, ClosePrice: p.ClosePrice, Note: p.Note,
	}
	r.Price = p.ClosePrice
	end := p.CloseTime
	if p.Status == positionHolding {
		r.Price, end = last.Close, last.Time+dayMillis
	}
	r.Profit, r.ProfitRate, r.Funding = p.profitAt(r.Price, end)
	if !tracked {
		return r
	}
	if x := st.Exit; x != nil {
		r.Advice = &positionAdviceResp{Time: b.candles[x.Index].Time, Code: x.Code, Reason: x.Reason}
		if !math.IsNaN(x.Price) {
			t := b.candles[x.FillIndex].Time
			_, rate, _ := p.profitAt(x.Price, t)
			price := x.Price
			r.Advice.FillTime, r.Advice.Price, r.Advice.ProfitRate = &t, &price, &rate
		}
	}
	if p.Status != positionHolding {
		if r.Advice == nil || r.Advice.Price == nil {
			_, rate, _ := p.profitAt(last.Close, last.Time+dayMillis)
			r.HoldRate = &rate
		}
		return r
	}
	if t := st.Touch; t != nil {
		r.Touch = &positionTouchResp{Time: b.candles[t.Index].Time, Extreme: t.Extreme, Level: t.Level}
	}
	dir := 1.0
	if h.Short {
		dir = -1
	}
	if lv, ok := h.Levels(b.track, n-1); ok {
		stop := h.StopPrice(strategy.DefaultStopRate)
		r.Levels = &positionLevelsResp{TargetName: lv.TargetName, Fixed: lv.Fixed, Fail: lv.Fail, StopPrice: stop, StopRoom: dir * (1 - stop/last.Close)}
		if !math.IsNaN(lv.Target) {
			target, room := lv.Target, dir*(lv.Target/last.Close-1)
			r.Levels.Target, r.Levels.Room = &target, &room
		}
	}
	return r
}

// streaks 每个信号是同一类信号连续出现的第几天，与 b.signals 一一对应
func (b *positionBook) streaks() []int {
	out := make([]int, len(b.signals))
	type run struct{ index, days int }
	last := map[strategy.ReasonCode]run{}
	for i, d := range b.signals {
		r := run{d.Index, 1}
		if p, ok := last[d.Signal.Code]; ok && p.index == d.Index-1 {
			r.days = p.days + 1
		}
		last[d.Signal.Code], out[i] = r, r.days
	}
	return out
}

// signalViews 最近的开仓信号，去掉已经买了的，以及空单暂停期里的；手里已有同方向持仓时标明是加仓
func (b *positionBook) signalViews(shortExits []*strategy.HoldingExit) []positionSignalResp {
	out := []positionSignalResp{}
	n := len(b.candles)
	streaks := b.streaks()
	for i, d := range slices.Backward(b.signals) {
		if d.Index < n-positionSignalDays {
			break
		}
		c := b.candles[d.Index]
		side, known := sideOf(d.Signal.Action), c.Time+dayMillis // 收盘后才知道有信号
		r := positionSignalResp{Side: side, Code: d.Signal.Code, Reason: d.Signal.Reason, SignalTime: c.Time, Plan: d.Plan, Status: "expired", Streak: streaks[i]}
		if d.Index == n-1 {
			r.Status = "pending"
		} else {
			open := b.candles[d.Index+1].Open
			r.NextOpen = &open
		}
		if side == string(strategy.DirectionShort) && slices.ContainsFunc(shortExits, func(x *strategy.HoldingExit) bool { return x.PausesShort(d.Index) }) {
			continue
		}
		taken := false
		for _, p := range b.positions {
			if p.Side != side {
				continue
			}
			if p.Status == positionSkipped {
				if p.SignalTime == c.Time {
					r.Status, r.SkipID = positionSkipped, p.ID
				}
				continue
			}
			taken = taken || p.SignalTime == c.Time
			// 当天的信号看现在有没有持仓，过期的看当时有没有
			held := p.OpenTime < known && (p.Status == positionHolding || p.CloseTime > known)
			r.Adding = r.Adding || held || r.Status == "pending" && p.Status == positionHolding
			if p.Status == positionClosed && p.CloseTime <= known+dayMillis && known-p.CloseTime < positionRecentDays*dayMillis {
				r.Tip = fmt.Sprintf("你 %s 刚平过仓，这可能还是同一波行情，不一定是新机会", time.UnixMilli(p.CloseTime).UTC().Format("2006-01-02"))
			}
		}
		if taken {
			continue
		}
		if r.Adding {
			r.AddNote, r.Tip = addNotes[r.Code], ""
		}
		out = append(out, r)
	}
	return out
}

// checkFill 核对成交价和时间，挡住输错的数字
func (b *positionBook) checkFill(t int64, price float64, now int64) error {
	if t > now+int64(5*time.Minute/time.Millisecond) {
		return errors.New("成交时间不能晚于现在")
	}
	if !(price > 0) || math.IsInf(price, 0) {
		return errors.New("成交价必须为正数")
	}
	i := b.index(t)
	if i < 0 {
		return errors.New("成交时间没有对应的日线")
	}
	n := len(b.candles)
	low, high := b.candles[n-1].Close*(1-positionLiveSlack), b.candles[n-1].Close*(1+positionLiveSlack)
	if i < n {
		low, high = b.candles[i].Low*(1-positionPriceSlack), b.candles[i].High*(1+positionPriceSlack)
	}
	if price < low || price > high {
		return fmt.Errorf("成交价 %.2f 和当时行情对不上（应在 %.2f 到 %.2f 之间），请检查价格和时间", price, low, high)
	}
	return nil
}

func (b *positionBook) find(id int64, status string) (*Position, error) {
	for _, p := range b.positions {
		if p.ID == id && p.Status == status {
			return p, nil
		}
	}
	return nil, errPositionMissing
}

// signal 找到用户要确认的那个信号，以及该信号已有的记录
func (b *positionBook) signal(side string, signalTime int64) (*Position, error) {
	for _, d := range b.signals {
		if d.Index < len(b.candles)-positionSignalDays || sideOf(d.Signal.Action) != side || b.candles[d.Index].Time != signalTime {
			continue
		}
		for _, p := range b.positions {
			if p.Side == side && p.SignalTime == signalTime {
				if p.Status != positionSkipped {
					return nil, errors.New("这个信号已经记录过了")
				}
				return p, nil
			}
		}
		return &Position{Symbol: b.symbol, Side: side, SignalTime: signalTime, Code: string(d.Signal.Code), Reason: truncate(d.Signal.Reason, 500)}, nil
	}
	return nil, fmt.Errorf("最近 %d 天没有这个信号", positionSignalDays)
}

// open 用户确认开仓，返回要保存的记录；同方向已有持仓时另记一笔，互不影响
func (b *positionBook) open(side string, signalTime, openTime int64, price, quantity float64, now int64) (*Position, error) {
	p, err := b.signal(side, signalTime)
	if err != nil {
		return nil, err
	}
	if openTime < signalTime+dayMillis {
		return nil, errors.New("成交时间不能早于信号当天收盘")
	}
	if err := b.checkFill(openTime, price, now); err != nil {
		return nil, err
	}
	if !(quantity > 0) || quantity > 1e12 {
		return nil, errors.New("数量必须为正数")
	}
	p.Status, p.OpenTime, p.OpenPrice, p.Quantity = positionHolding, openTime, price, quantity
	return p, nil
}

func (b *positionBook) skip(side string, signalTime int64) (*Position, error) {
	p, err := b.signal(side, signalTime)
	if err != nil {
		return nil, err
	}
	p.Status = positionSkipped
	return p, nil
}

func (b *positionBook) close(id, closeTime int64, price float64, note string, now int64) (*Position, error) {
	p, err := b.find(id, positionHolding)
	if err != nil {
		return nil, err
	}
	if closeTime <= p.OpenTime {
		return nil, errors.New("平仓时间必须晚于开仓时间")
	}
	if err := b.checkFill(closeTime, price, now); err != nil {
		return nil, err
	}
	p.Status, p.CloseTime, p.ClosePrice, p.Note = positionClosed, closeTime, price, truncate(strings.TrimSpace(note), 200)
	return p, nil
}

// reopen 撤销平仓
func (b *positionBook) reopen(id int64) (*Position, error) {
	p, err := b.find(id, positionClosed)
	if err != nil {
		return nil, err
	}
	p.Status, p.CloseTime, p.ClosePrice, p.Note = positionHolding, 0, 0, ""
	return p, nil
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
