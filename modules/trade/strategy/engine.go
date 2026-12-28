// Package strategy 日线交易策略及回测引擎
//
// 结构：
//   - engine.go：通用类型、策略接口、注册表、逐根K线撮合引擎（成交、手续费、止损、收益统计）
//   - 每个策略一个文件，只负责计算指标并给出买卖信号，新增策略后在 registry 中注册，要在页面上单独显示时再加入 listed
//
// 撮合规则与 TradingView 默认一致：每根K线收盘时计算信号，市价单在下一根K线开盘价成交；
// 止损单在K线内触发，开盘即越过止损价时按开盘价成交。满仓进出，同一时间只持有一个方向的仓位；
// 平仓信号当天若同时出现反方向的开仓信号，次日开盘平仓后立即反手。开平双边按手续费率扣费。
// 页面回测把多单、空单分成两本独立的账，各跑一遍再合并；也可以共用一笔资金轮流用，见 books.go。
//
// 空单按 1 倍、不加杠杆计算：以全部资金作保证金，卖出等值数量，持仓期间每天按收盘市值计资金费和借币利息，平仓时结算。
package strategy

import (
	"fmt"
	"math"
	"strings"
)

// DefaultFeeRate 默认手续费率，币安现货普通用户买卖各 0.1%
const DefaultFeeRate = 0.001

// 默认按永续合约做空：没有借币利息，资金费率取交易所的基准值万分之一（每 8 小时）
const (
	DefaultShortRate   = 0.0
	DefaultFundingRate = 0.0001
)

// fundingPerDay 每天结算资金费的次数（每 8 小时一次）
const fundingPerDay = 3

// DefaultStopRate 默认止损比例。止损是防极端亏损的，不是用来提高收益的：BTC 历史上 3%～5% 会频繁触发、收益大减，
// 10% 能把最差一笔从 -16.4% 收到约 -10%，且多数交易不受影响
const DefaultStopRate = 0.1

// Action 操作类型
type Action string

const (
	ActionNone  Action = ""
	ActionBuy   Action = "buy"   // 开多
	ActionSell  Action = "sell"  // 平多
	ActionShort Action = "short" // 开空
	ActionCover Action = "cover" // 平空
)

// IsEntry 是否为开仓操作
func (a Action) IsEntry() bool { return a == ActionBuy || a == ActionShort }

// Direction 允许交易的方向
type Direction string

const (
	DirectionBoth  Direction = "both"
	DirectionLong  Direction = "long"  // 只做多
	DirectionShort Direction = "short" // 只做空
)

// 引擎统一触发的平仓原因，不属于某个策略
const (
	ReasonStopLoss    ReasonCode = "stop_loss"   // 固定比例止损
	ReasonLiquidation ReasonCode = "liquidation" // 空单亏光保证金
)

// EngineReasonLabels 引擎平仓原因的中文标签
var EngineReasonLabels = map[ReasonCode]string{
	ReasonStopLoss:    "止损",
	ReasonLiquidation: "空单爆仓",
}

// ReasonCode 买卖原因代码，由各策略定义，便于统计分析
type ReasonCode string

// Market 策略适用的市场环境
type Market string

const (
	MarketBull  Market = "bull"  // 牛市（趋势上涨）
	MarketRange Market = "range" // 震荡市
	MarketBear  Market = "bear"  // 熊市（趋势下跌）
	MarketAuto  Market = "auto"  // 不限环境：先判断市场阶段，再分派给对应策略
	// MarketUnknown 指标数据不足，无法判断市场阶段
	MarketUnknown Market = "unknown"
)

// MarketLabels 市场环境中文名
var MarketLabels = map[Market]string{
	MarketBull:    "牛市",
	MarketRange:   "震荡市",
	MarketBear:    "熊市",
	MarketAuto:    "自适应",
	MarketUnknown: "数据不足",
}

// Candle 策略需要的K线字段
type Candle struct {
	Time   int64 // 开盘时间（毫秒）
	Open   float64
	High   float64
	Low    float64
	Close  float64
	Volume float64
}

// Params 回测参数
type Params struct {
	FeeRate     float64         // 单边手续费率
	ShortRate   float64         // 借币年利率，按日计息，0 表示不计
	FundingRate float64         // 做空资金费率（每 8 小时），正数空单收钱、负数空单付钱，0 表示不计；多单按现货计算，不涉及
	StopRate    float64         // 止损比例，价格朝不利方向偏离开仓价这么多时盘中平仓，0 表示不止损
	Direction   Direction       // 允许交易的方向，空值等同 both
	EntryMarket Market          // 只在该市场阶段开仓（按信号当天的阶段），空值为不限；只对 AutoRegime 有效，平仓规则不变
	EntryCodes  []ReasonCode    // 只开这几类单子（开仓原因代码），空为不限；只对 AutoRegime 有效，平仓规则不变
	Shared      bool            // 多单、空单共用一笔资金轮流用（见 BacktestShared），只影响规则说明
	Options     map[string]bool // 策略开关，键见 Info.Options
}

// Option 读取开关，未设置时取策略定义的默认值
func (p Params) Option(s Strategy, key string) bool {
	if v, ok := p.Options[key]; ok {
		return v
	}
	for _, o := range s.Info().Options {
		if o.Key == key {
			return o.Default
		}
	}
	return false
}

// OptionInfo 策略开关说明
type OptionInfo struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Default     bool   `json:"default"`
}

// IndicatorInfo 信号快照中指标字段的说明
type IndicatorInfo struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// EntryType 开仓类型：用通俗的话说明这笔为什么开、打算怎么平，与带具体数值的 Signal.Reason 配合展示
type EntryType struct {
	Label string `json:"label"` // 类型名，如「超跌单」
	Why   string `json:"why"`
}

// Info 策略元信息
type Info struct {
	ID           string                `json:"id"`
	Name         string                `json:"name"`
	Market       Market                `json:"market"`
	MarketLabel  string                `json:"market_label"`
	Source       string                `json:"source"`      // 来源（原始脚本文件）
	Description  string                `json:"description"` // 一句话介绍
	Notes        []string              `json:"notes"`       // 复刻说明、与原脚本的差异等
	Options      []OptionInfo          `json:"options"`
	ReasonLabels map[ReasonCode]string `json:"reason_labels"`
	// EntryTypes 开仓原因代码 → 开仓类型，每个开仓原因都要有
	EntryTypes map[ReasonCode]EntryType `json:"entry_types"`
	Indicators []IndicatorInfo          `json:"indicators"`  // 信号快照字段
	WarmupBars int                      `json:"warmup_bars"` // 指标预热所需K线数
	Directions []Direction              `json:"directions"`  // 支持的方向：long、short
	// Setups 可以单独筛选回测的各类单子，按阶段分组；不支持筛选的策略为空
	Setups []RuleGroup `json:"setups"`
}

// Rules 策略规则说明（随参数变化），按「市场阶段 → 单子」列出，页面据此画成表格
type Rules struct {
	Groups     []RuleGroup  `json:"groups"`
	Common     []CommonRule `json:"common"`     // 不属于某一类单子的规则
	Indicators string       `json:"indicators"` // 用到的指标及参数
	StopLoss   string       `json:"stop_loss"`  // 不止损时为空
	Execution  string       `json:"execution"`
}

// RuleGroup 一个市场阶段下的各类单子
type RuleGroup struct {
	Market Market  `json:"market"`
	Label  string  `json:"label"`
	When   string  `json:"when"` // 怎么判断处于该阶段
	Setups []Setup `json:"setups"`
}

// Setup 一类单子的开仓、平仓规则
type Setup struct {
	Code  ReasonCode `json:"code"` // 对应的开仓原因，名称与 Info.EntryTypes 一致
	Side  Direction  `json:"side"` // long 或 short
	Label string     `json:"label"`
	Entry []string   `json:"entry"` // 开仓条件，须同时满足
	Exit  []string   `json:"exit"`  // 平仓条件，满足任一条即可
}

// CommonRule 对多类单子都适用的规则
type CommonRule struct {
	Side Direction `json:"side"` // 只与该方向有关，both 为都有关
	Text string    `json:"text"`
}

// Has 是否有该方向的开仓规则
func (r Rules) Has(side Direction) bool {
	for _, g := range r.Groups {
		for _, s := range g.Setups {
			if s.Side == side {
				return true
			}
		}
	}
	return false
}

// Strategy 一个交易策略
type Strategy interface {
	Info() Info
	Rules(p Params) Rules
	// Prepare 在全部K线（含预热数据）上计算指标，返回逐根K线判断信号的 Evaluator
	Prepare(candles []Candle, p Params) Evaluator
}

// Evaluator 在第 i 根K线收盘时判断信号
type Evaluator interface {
	// Entry 空仓时的买入信号
	Entry(i int) Signal
	// Exit 持仓时的平仓信号（下一根开盘市价全平），按 pos.Short 区分平多还是平空
	Exit(i int, pos *Position) Signal
	// Snapshot 第 i 根K线的价格与指标，跳过数据不足的指标
	Snapshot(i int) map[string]float64
}

// ShortEvaluator 支持做空的策略实现此接口
type ShortEvaluator interface {
	// EntryShort 可以开空时的开空信号
	EntryShort(i int) Signal
}

// ReadyChecker 指标需要预热的策略实现此接口：第 i 根K线的指标都已有效时返回 true，之前不买入。
// 回测区间从数据最早处开始时（没有更早的K线可预热），开头一段指标不完整，按残缺指标交易会产生失真的信号
type ReadyChecker interface {
	Ready(i int) bool
}

// StopUpdater 需要挂止损单的策略实现此接口：持仓且无卖出信号时，在收盘后更新 pos.Stops
type StopUpdater interface {
	UpdateStops(i int, pos *Position)
}

// Signal 某根K线收盘时产生的信号
type Signal struct {
	Action Action
	Code   ReasonCode
	Reason string
}

// Stop 止损单，价格为 NaN 表示未挂单；多个止损单同时存在时离现价最近的先触发（多单取最高价，空单取最低价）
type Stop struct {
	Code   ReasonCode
	Price  float64
	Reason string // 触发时的说明，%.2f 处填入止损价
}

// Position 当前持仓
type Position struct {
	Short      bool // 空单
	EntryIndex int
	EntryPrice float64
	Quantity   float64 // 扣除开仓手续费后的数量
	Cost       float64 // 开仓投入的资金（含手续费），空单为保证金
	Interest   float64 // 空单累计的借币利息
	Funding    float64 // 空单累计收到的资金费，负数为付出
	Stops      map[ReasonCode]Stop
	// SignalIndex 产生开仓信号的K线下标，0 表示成交前一根。回测总是次日开盘成交，不用设置；实际持仓可能晚几天才买，见 holding.go
	SignalIndex int
}

// signalIndex 产生开仓信号的K线下标，据此判断持仓属于哪一类单子
func (p *Position) signalIndex() int {
	if p.SignalIndex > 0 {
		return p.SignalIndex
	}
	return p.EntryIndex - 1
}

// SetStop 挂出或更新止损单
func (p *Position) SetStop(s Stop) {
	if p.Stops == nil {
		p.Stops = map[ReasonCode]Stop{}
	}
	p.Stops[s.Code] = s
}

// value 按 price 平仓并扣除手续费后到手的资金。空单为 保证金 + 开平价差 + 资金费 - 借币利息，最多亏光保证金
func (p *Position) value(price, feeRate float64) float64 {
	if p.Short {
		return math.Max(0, p.Quantity*(2*p.EntryPrice-price)-p.Quantity*price*feeRate+p.Funding-p.Interest)
	}
	return p.Quantity * price * (1 - feeRate)
}

func (p *Position) activeStop() (Stop, bool) {
	var best Stop
	found := false
	for _, s := range p.Stops {
		if math.IsNaN(s.Price) {
			continue
		}
		if !found || (s.Price > best.Price) != p.Short {
			best, found = s, true
		}
	}
	return best, found
}

// Trade 一条成交记录
type Trade struct {
	Action     Action
	Time       int64   // 成交K线的开盘时间
	SignalTime int64   // 产生信号的K线开盘时间（市价单为前一根，止损单为成交当根）
	Price      float64 // 成交价
	Quantity   float64 // 成交数量（开仓为扣费后的数量）
	Amount     float64 // 资金变动：开仓为投入资金（含手续费），平仓为扣费后到手资金
	Fee        float64
	Interest   float64 // 空单平仓时扣除的借币利息，其余为 0
	Funding    float64 // 空单平仓时结算的资金费，正数为收到、负数为付出，其余为 0
	ReasonCode ReasonCode
	Reason     string
	Indicators map[string]float64 // 信号K线的价格与指标
	Plan       *Plan              // 开仓时的压力位、认错位、盈亏比，仅开仓有
	// 以下仅平仓记录有效
	Profit     float64 // 本笔净收益 = 平仓到手资金 - 开仓投入资金
	ProfitRate float64 // 本笔净收益率
}

// PendingSignal 最后一根K线收盘产生、将在下一根K线开盘执行的信号
type PendingSignal struct {
	Action     Action
	Code       ReasonCode
	Reason     string
	SignalTime int64
	Indicators map[string]float64
	Plan       *Plan // 仅开仓有
}

// Summary 回测汇总，收益均已扣除手续费
type Summary struct {
	InitialCapital  float64
	FeeRate         float64
	TotalFee        float64
	ShortRate       float64 // 借币年利率
	TotalInterest   float64 // 累计借币利息，含未平仓部分
	FundingRate     float64 // 做空资金费率（每 8 小时）
	TotalFunding    float64 // 累计收到的资金费，负数为付出，含未平仓部分
	FinalCapital    float64 // 已平仓后的资金（不含未平仓浮动盈亏）
	TotalProfit     float64
	TotalReturnRate float64
	TradeCount      int
	WinCount        int
	WinRate         float64
	// 区间结束时仍持仓：按最后收盘价卖出（扣卖出手续费）估算
	Holding            bool
	FloatingProfit     float64
	FloatingProfitRate float64
	Equity             float64
	EquityReturnRate   float64
}

// Result 回测结果
type Result struct {
	Trades  []Trade
	Summary Summary
	Pending []PendingSignal // 反手时为先平仓、后开仓两个
}

// ================= 注册表 =================

// DefaultID 默认策略
const DefaultID = "auto_regime"

// registry 全部策略。各阶段的子策略由 AutoRegime 调用，也可按 ID 单独回测
var registry = []Strategy{
	AutoRegime{},
	BullTrend{},
	BearTrend{},
	RangeEMAMACD{},
}

// listed 页面上显示的策略；子策略单独跑意义不大，不显示
var listed = []Strategy{
	AutoRegime{},
}

// List 页面上显示的策略的元信息
func List() []Info {
	infos := make([]Info, len(listed))
	for i, s := range listed {
		infos[i] = s.Info()
	}
	return infos
}

// Get 按 ID 获取策略，包括页面上不显示的
func Get(id string) (Strategy, bool) {
	for _, s := range registry {
		if s.Info().ID == id {
			return s, true
		}
	}
	return nil, false
}

func percent(rate float64) string {
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.3f", rate*100), "0"), ".") + "%"
}

// ExecutionRule 通用的成交规则说明
func ExecutionRule(p Params) string {
	holding := "未计资金费"
	if p.FundingRate != 0 {
		side := "收取"
		if p.FundingRate < 0 {
			side = "支付"
		}
		holding = fmt.Sprintf("每 8 小时按 %s %s资金费（固定费率，实际每次都会变）", percent(math.Abs(p.FundingRate)), side)
	}
	if p.ShortRate > 0 {
		holding += fmt.Sprintf("，借币按年利率 %s 每天计息", percent(p.ShortRate))
	}
	funds := "多单、空单各用自己的资金，互不影响，各自同时只持有一笔"
	if p.Shared {
		funds = "多单、空单共用一笔资金轮流用，同时只持有一笔，手里有单子时不开反方向的单"
	}
	return fmt.Sprintf("每天收盘时判断信号，次日开盘价满仓成交（与 TradingView 一致）；%s；开平各收 %s 手续费，收益均为扣费后净值；空单按 1 倍、不加杠杆计算，%s；暂不计滑点", funds, percent(p.FeeRate), holding)
}

// StopRule 止损规则说明，不止损时为空
func StopRule(rate float64) string {
	if rate <= 0 {
		return ""
	}
	return fmt.Sprintf("价格朝不利方向偏离开仓价 %s 时盘中平仓（多单跌 %s、空单涨 %s），跳空越过止损价时按开盘价成交", percent(rate), percent(rate), percent(rate))
}

// ================= 撮合引擎 =================

type order struct {
	sig        Signal
	signalTime int64
	snapshot   map[string]float64
	plan       *Plan // 仅开仓有
}

// Backtest 用策略回测；candles 含指标预热数据，从 startIndex 开始交易
func Backtest(s Strategy, candles []Candle, startIndex int, initialCapital float64, p Params) Result {
	return Simulate(s.Prepare(candles, p), candles, startIndex, initialCapital, p)
}

// Simulate 逐根K线模拟交易
func Simulate(ev Evaluator, candles []Candle, startIndex int, initialCapital float64, p Params) Result {
	res := Result{Trades: []Trade{}}
	s := &res.Summary
	feeRate := p.FeeRate
	cash := initialCapital
	var pos *Position
	var pending []*order // 按执行顺序：平仓在前，开仓在后
	stops, _ := ev.(StopUpdater)
	ready, _ := ev.(ReadyChecker)
	shorts, _ := ev.(ShortEvaluator)
	allowLong, allowShort := p.Direction != DirectionShort, p.Direction != DirectionLong && shorts != nil

	open := func(i int, price float64, o *order) {
		fee := cash * feeRate
		pos = &Position{Short: o.sig.Action == ActionShort, EntryIndex: i, EntryPrice: price, Quantity: (cash - fee) / price, Cost: cash}
		if pos.Short {
			pos.SetStop(Stop{ReasonLiquidation, 2 * price / (1 + feeRate), "空单爆仓：涨到 %.2f，保证金亏光"})
		}
		if p.StopRate > 0 {
			if pos.Short {
				pos.SetStop(Stop{ReasonStopLoss, price * (1 + p.StopRate), "止损：比开空价上涨 " + strings.ReplaceAll(percent(p.StopRate), "%", "%%") + "，触及止损价 %.2f"})
			} else {
				pos.SetStop(Stop{ReasonStopLoss, price * (1 - p.StopRate), "止损：比买入价下跌 " + strings.ReplaceAll(percent(p.StopRate), "%", "%%") + "，触及止损价 %.2f"})
			}
		}
		res.Trades = append(res.Trades, Trade{
			Action: o.sig.Action, Time: candles[i].Time, SignalTime: o.signalTime, Price: price,
			Quantity: pos.Quantity, Amount: cash, Fee: fee,
			ReasonCode: o.sig.Code, Reason: o.sig.Reason, Indicators: o.snapshot, Plan: o.plan,
		})
		s.TotalFee += fee
		cash = 0
	}
	// accrue 空单计一天的利息和资金费
	accrue := func(price float64) {
		if pos.Short {
			interest := pos.Quantity * price * p.ShortRate / 365
			pos.Interest += interest
			s.TotalInterest += interest
			funding := pos.Quantity * price * p.FundingRate * fundingPerDay
			pos.Funding += funding
			s.TotalFunding += funding
		}
	}
	closePos := func(i int, price float64, o *order) {
		if o.signalTime == candles[i].Time {
			accrue(price) // 盘中平仓，当天也计息
		}
		fee := pos.Quantity * price * feeRate
		proceeds := pos.value(price, feeRate)
		t := Trade{
			Action: closeAction(pos), Time: candles[i].Time, SignalTime: o.signalTime, Price: price,
			Quantity: pos.Quantity, Amount: proceeds, Fee: fee, Interest: pos.Interest, Funding: pos.Funding,
			ReasonCode: o.sig.Code, Reason: o.sig.Reason, Indicators: o.snapshot,
			Profit: proceeds - pos.Cost, ProfitRate: proceeds/pos.Cost - 1,
		}
		res.Trades = append(res.Trades, t)
		s.TotalFee += fee
		s.TradeCount++
		if t.Profit > 0 {
			s.WinCount++
		}
		cash = proceeds
		pos = nil
	}
	// entry 第 i 根收盘时的开仓信号，多空同时满足时做多
	entry := func(i int, long, short bool) Signal {
		if ready != nil && !ready.Ready(i) {
			return Signal{}
		}
		if long && allowLong {
			if sig := ev.Entry(i); sig.Action != ActionNone {
				return sig
			}
		}
		if short && allowShort {
			return shorts.EntryShort(i)
		}
		return Signal{}
	}

	for i := startIndex; i < len(candles); i++ {
		c := candles[i]

		// 1. 上一根收盘产生的市价单，按本根开盘价成交
		for _, o := range pending {
			if o.sig.Action.IsEntry() && pos == nil && cash > 0 {
				open(i, c.Open, o)
			} else if !o.sig.Action.IsEntry() && pos != nil {
				closePos(i, c.Open, o)
			}
		}
		pending = nil

		// 2. 盘中检查止损单，跳空越过止损价时按开盘价成交
		if pos != nil {
			if stop, ok := pos.activeStop(); ok && (!pos.Short && c.Low <= stop.Price || pos.Short && c.High >= stop.Price) {
				price := math.Min(stop.Price, c.Open)
				if pos.Short {
					price = math.Max(stop.Price, c.Open)
				}
				sig := Signal{closeAction(pos), stop.Code, fmt.Sprintf(stop.Reason, stop.Price)}
				closePos(i, price, &order{sig: sig, signalTime: c.Time, snapshot: ev.Snapshot(i)})
			}
		}

		if pos != nil {
			accrue(c.Close)
		}

		// 3. 本根收盘计算信号；平仓当天出现反方向的开仓信号时，次日一并反手
		var sigs []Signal
		if pos == nil {
			sigs = append(sigs, entry(i, true, true))
		} else if exit := ev.Exit(i, pos); exit.Action != ActionNone {
			sigs = append(sigs, exit, entry(i, pos.Short, !pos.Short))
		} else if stops != nil {
			stops.UpdateStops(i, pos)
		}
		for _, sig := range sigs {
			if sig.Action != ActionNone {
				pending = append(pending, &order{sig: sig, signalTime: c.Time, snapshot: ev.Snapshot(i), plan: entryPlan(ev, i, sig, c.Close, p.StopRate)})
			}
		}
	}

	for _, o := range pending {
		res.Pending = append(res.Pending, PendingSignal{
			Action: o.sig.Action, Code: o.sig.Code, Reason: o.sig.Reason, SignalTime: o.signalTime, Indicators: o.snapshot, Plan: o.plan,
		})
	}

	s.InitialCapital = initialCapital
	s.FeeRate = feeRate
	s.ShortRate = p.ShortRate
	s.FundingRate = p.FundingRate
	s.FinalCapital = cash
	s.Equity = cash
	if pos != nil && len(candles) > 0 {
		last := candles[len(candles)-1].Close
		liquidation := pos.value(last, feeRate)
		s.Holding = true
		s.FinalCapital = pos.Cost
		s.FloatingProfit = liquidation - pos.Cost
		s.FloatingProfitRate = liquidation/pos.Cost - 1
		s.Equity = liquidation
	}
	s.TotalProfit = s.FinalCapital - initialCapital
	if initialCapital > 0 {
		s.TotalReturnRate = s.FinalCapital/initialCapital - 1
		s.EquityReturnRate = s.Equity/initialCapital - 1
	}
	if s.TradeCount > 0 {
		s.WinRate = float64(s.WinCount) / float64(s.TradeCount)
	}
	return res
}

// closeAction 平掉该仓位的操作
func closeAction(pos *Position) Action {
	if pos.Short {
		return ActionCover
	}
	return ActionSell
}

// snapshot 生成信号快照的辅助函数：价格字段 + 有效的指标值
func snapshot(c Candle, i int, series map[string][]float64) map[string]float64 {
	m := map[string]float64{
		"open": c.Open, "high": c.High, "low": c.Low, "close": c.Close, "volume": c.Volume,
	}
	for k, s := range series {
		if i < len(s) && !math.IsNaN(s[i]) {
			m[k] = s[i]
		}
	}
	return m
}
