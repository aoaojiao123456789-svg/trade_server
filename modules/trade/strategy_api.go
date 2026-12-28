package openapi

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/TangSengDaoDao/TangSengDaoDaoServer/modules/trade/strategy"
	"github.com/TangSengDaoDao/TangSengDaoDaoServerLib/pkg/wkhttp"
	"go.uber.org/zap"
)

const (
	defaultBacktestCapital = 10000
	// 资金方式：多空各自独立，或共用一笔资金轮流用
	capitalSeparate        = "separate"
	capitalShared          = "shared"
	maxBacktestFeeRate     = 0.01
	maxBacktestStopLoss    = 0.5
	maxBacktestShortRate   = 1
	maxBacktestFundingRate = 0.01
)

// regimeAll 不限市场阶段
const regimeAll strategy.Market = "all"

// setupAll 不限单子类型
const setupAll = "all"

type backtestTradeResp struct {
	Action     strategy.Action     `json:"action"`      // buy 开多 / sell 平多 / short 开空 / cover 平空
	Time       int64               `json:"time"`        // 成交K线的开盘时间（毫秒）
	SignalTime int64               `json:"signal_time"` // 产生信号的K线开盘时间：市价单为成交前一天收盘，止损单为成交当天
	Price      float64             `json:"price"`       // 成交价：市价单为成交当天开盘价，止损单为止损价或跳空开盘价
	Quantity   float64             `json:"quantity"`
	Amount     float64             `json:"amount"` // 开仓为投入资金（含手续费），平仓为扣费后到手资金
	Fee        float64             `json:"fee"`
	Interest   float64             `json:"interest"` // 空单平仓时扣除的借币利息，其余为 0
	Funding    float64             `json:"funding"`  // 空单平仓时结算的资金费，正数为收到、负数为付出，其余为 0
	ReasonCode strategy.ReasonCode `json:"reason_code"`
	Reason     string              `json:"reason"`
	Indicators map[string]float64  `json:"indicators"`  // 信号K线的价格与策略指标
	Profit     *float64            `json:"profit"`      // 本笔净收益（已计双边手续费、资金费和借币利息），仅平仓有值
	ProfitRate *float64            `json:"profit_rate"` // 本笔净收益率，仅平仓有值
	Plan       *strategy.Plan      `json:"plan"`        // 开仓时的压力位、认错位、盈亏比，仅开仓有值
}

type backtestSummaryResp struct {
	InitialCapital     float64 `json:"initial_capital"`
	FeeRate            float64 `json:"fee_rate"`
	TotalFee           float64 `json:"total_fee"`
	ShortRate          float64 `json:"short_rate"`     // 借币年利率
	TotalInterest      float64 `json:"total_interest"` // 累计借币利息，含未平仓部分
	FundingRate        float64 `json:"funding_rate"`   // 做空资金费率（每 8 小时）
	TotalFunding       float64 `json:"total_funding"`  // 累计收到的资金费，负数为付出，含未平仓部分
	FinalCapital       float64 `json:"final_capital"`
	TotalProfit        float64 `json:"total_profit"`
	TotalReturnRate    float64 `json:"total_return_rate"`
	TradeCount         int     `json:"trade_count"`
	WinCount           int     `json:"win_count"`
	WinRate            float64 `json:"win_rate"`
	Holding            bool    `json:"holding"`
	FloatingProfit     float64 `json:"floating_profit"`
	FloatingProfitRate float64 `json:"floating_profit_rate"`
	Equity             float64 `json:"equity"`
	EquityReturnRate   float64 `json:"equity_return_rate"`
}

// 区间最后一天收盘产生、将在下一天开盘执行的信号
type pendingSignalResp struct {
	Action     strategy.Action     `json:"action"`
	ReasonCode strategy.ReasonCode `json:"reason_code"`
	Reason     string              `json:"reason"`
	SignalTime int64               `json:"signal_time"`
	Indicators map[string]float64  `json:"indicators"`
	Plan       *strategy.Plan      `json:"plan"` // 仅开仓有值
}

// 持仓期间新出现的开仓信号，没有成交，不计入交易和收益，只供展示
type heldSignalResp struct {
	Action     strategy.Action     `json:"action"` // buy / short
	ReasonCode strategy.ReasonCode `json:"reason_code"`
	Reason     string              `json:"reason"`
	SignalTime int64               `json:"signal_time"`
	Days       int                 `json:"days"` // 持仓期间连续出现的天数
	Plan       *strategy.Plan      `json:"plan"`
	Exit       *heldExitResp       `json:"exit"`      // 如果当时跟了，按规则的卖点；还没到卖点时为空
	HoldRate   *float64            `json:"hold_rate"` // 跟了且还没卖出时，到最后收盘的收益率（扣费后）；还没成交时为空
}

// 跟了持仓期间的信号后，按规则平仓的那一天
type heldExitResp struct {
	Action     strategy.Action     `json:"action"` // sell / cover
	ReasonCode strategy.ReasonCode `json:"reason_code"`
	Reason     string              `json:"reason"`
	SignalTime int64               `json:"signal_time"`
	// 以下在下一天开盘才成交时为空
	Time       *int64   `json:"time"`
	Price      *float64 `json:"price"`
	ProfitRate *float64 `json:"profit_rate"` // 扣费后
}

// 区间内一段连续处于同一市场阶段的K线
type regimeSegmentResp struct {
	Regime     strategy.Market `json:"regime"` // bull / bear / range / unknown
	Label      string          `json:"label"`
	StartTime  int64           `json:"start_time"` // 首根K线开盘时间（毫秒）
	EndTime    int64           `json:"end_time"`   // 末根K线开盘时间（毫秒）
	Days       int             `json:"days"`
	ChangeRate float64         `json:"change_rate"` // 首根开盘到末根收盘的涨跌幅
}

// backtestBookResp 一本独立的账（多单或空单）
type backtestBookResp struct {
	Side    strategy.Direction  `json:"side"` // long / short，共用资金时为 both
	Summary backtestSummaryResp `json:"summary"`
}

// BacktestResponse 回测接口返回
type BacktestResponse struct {
	StrategyID      string                                     `json:"strategy_id"`
	Strategy        string                                     `json:"strategy"`
	Market          strategy.Market                            `json:"market"`
	MarketLabel     string                                     `json:"market_label"`
	Notes           []string                                   `json:"notes"`
	Rules           strategy.Rules                             `json:"rules"`
	Options         map[string]bool                            `json:"options"` // 本次回测各开关的取值
	ReasonLabels    map[strategy.ReasonCode]string             `json:"reason_labels"`
	EntryTypes      map[strategy.ReasonCode]strategy.EntryType `json:"entry_types"` // 开仓原因代码 → 开仓类型与通俗说明
	IndicatorLabels []strategy.IndicatorInfo                   `json:"indicator_labels"`
	Symbol          string                                     `json:"symbol"`
	StartTime       int64                                      `json:"start_time"`
	EndTime         int64                                      `json:"end_time"`
	Trades          []*backtestTradeResp                       `json:"trades"`          // 多空两本账合在一起，按成交时间排列
	Summary         backtestSummaryResp                        `json:"summary"`         // 各本账合计
	Books           []backtestBookResp                         `json:"books"`           // 多单、空单各自的汇总，只含本次回测的方向；共用资金时只有一本
	CapitalMode     string                                     `json:"capital_mode"`    // separate / shared
	PendingSignals  []pendingSignalResp                        `json:"pending_signals"` // 多单、空单可能各有一个
	HeldSignals     []heldSignalResp                           `json:"held_signals"`    // 持仓期间新出现的开仓信号，按时间升序；只供展示，不影响收益
	Direction       strategy.Direction                         `json:"direction"`       // 本次回测的交易方向
	Regime          strategy.Market                            `json:"regime"`          // 本次回测只在该市场阶段开仓，all 为不限
	StopLoss        float64                                    `json:"stop_loss"`       // 本次回测的止损比例，0 表示不止损
	Setups          []strategy.ReasonCode                      `json:"setups"`          // 本次回测只开这几类单子（开仓原因代码），按规则表的顺序，空为不限
	Regimes         []regimeSegmentResp                        `json:"regimes"`         // 区间内的市场阶段，按时间升序
}

// BacktestRequest 回测参数
type BacktestRequest struct {
	StrategyID   string
	Symbol       string
	StartTime    int64
	EndTime      int64
	LongCapital  float64 // 多单的初始资金
	ShortCapital float64 // 空单的初始资金，与多单互相独立
	Shared       bool    // 多空共用一笔资金，此时用 Capital，不用上面两项
	Capital      float64
	FeeRate      float64
	Options      map[string]bool
	Direction    strategy.Direction
	Regime       strategy.Market       // 只在该市场阶段开仓，空值或 all 为不限，只对自适应策略有效
	Setups       []strategy.ReasonCode // 只开这几类单子，空为不限，只对自适应策略有效
	StopLoss     float64
	ShortRate    float64
	FundingRate  float64
}

// getStrategies 策略列表
func (o *OpenAPI) getStrategies(c *wkhttp.Context) {
	c.Response(strategy.List())
}

// getStrategyBacktest 用策略回测时间段内的日线，返回每笔买卖记录与汇总
// 参数: strategy 策略ID(默认 auto_regime)，symbol/start_time/end_time 同K线接口，long_capital/short_capital 多单、空单各自的初始资金(默认都是10000，互相独立)，
// capital_mode 资金方式 separate(默认，各自独立)或 shared(共用一笔资金轮流用，初始资金为 capital，默认20000)，
// fee_rate 单边手续费率(默认0.001)，options 开启的策略开关，逗号分隔（见 /v1/strategies 的 options），
// direction 交易方向 both/long/short(默认both)，regime 只在该市场阶段开仓 all/bull/range/bear(默认all)，setup 只开某几类单子，逗号分隔，取值为 /v1/strategies 里 setups 的 code(默认all)，
// stop_loss 止损比例(默认见 strategy.DefaultStopRate，0 为不止损)，
// short_rate 借币年利率(默认见 strategy.DefaultShortRate，0 为不计利息)，
// funding_rate 做空资金费率/8小时(默认见 strategy.DefaultFundingRate，正数空单收钱、负数付钱)
func (o *OpenAPI) getStrategyBacktest(c *wkhttp.Context) {
	q, err := parseKlineQuery(c)
	if err != nil {
		c.ResponseError(err)
		return
	}
	req := BacktestRequest{
		StrategyID:   strings.TrimSpace(c.Query("strategy")),
		Symbol:       q.symbol,
		StartTime:    q.startTime,
		EndTime:      q.endTime,
		LongCapital:  defaultBacktestCapital,
		ShortCapital: defaultBacktestCapital,
		Capital:      2 * defaultBacktestCapital,
		FeeRate:      strategy.DefaultFeeRate,
		Options:      map[string]bool{},
		Direction:    strategy.DirectionBoth,
		StopLoss:     strategy.DefaultStopRate,
		ShortRate:    strategy.DefaultShortRate,
		FundingRate:  strategy.DefaultFundingRate,
	}
	if req.StrategyID == "" {
		req.StrategyID = strategy.DefaultID
	}
	s, ok := strategy.Get(req.StrategyID)
	if !ok {
		c.ResponseError(errors.New("策略不存在"))
		return
	}
	for key, capital := range map[string]*float64{"long_capital": &req.LongCapital, "short_capital": &req.ShortCapital, "capital": &req.Capital} {
		if v := strings.TrimSpace(c.Query(key)); v != "" {
			*capital, err = strconv.ParseFloat(v, 64)
			if err != nil || !(*capital > 0) || math.IsInf(*capital, 0) {
				c.ResponseError(errors.New(key + "必须为正数"))
				return
			}
		}
	}
	switch strings.TrimSpace(c.Query("capital_mode")) {
	case "", capitalSeparate:
	case capitalShared:
		req.Shared = true
	default:
		c.ResponseError(errors.New("capital_mode只能是separate或shared"))
		return
	}
	if v := strings.TrimSpace(c.Query("fee_rate")); v != "" {
		req.FeeRate, err = strconv.ParseFloat(v, 64)
		if err != nil || req.FeeRate < 0 || req.FeeRate > maxBacktestFeeRate {
			c.ResponseError(errors.New("fee_rate需在0到0.01之间"))
			return
		}
	}
	if v := strings.TrimSpace(c.Query("short_rate")); v != "" {
		req.ShortRate, err = strconv.ParseFloat(v, 64)
		if err != nil || !(req.ShortRate >= 0 && req.ShortRate <= maxBacktestShortRate) {
			c.ResponseError(errors.New("short_rate需在0到1之间"))
			return
		}
	}
	if v := strings.TrimSpace(c.Query("funding_rate")); v != "" {
		req.FundingRate, err = strconv.ParseFloat(v, 64)
		if err != nil || !(math.Abs(req.FundingRate) <= maxBacktestFundingRate) {
			c.ResponseError(errors.New("funding_rate需在-0.01到0.01之间"))
			return
		}
	}
	if v := strings.TrimSpace(c.Query("stop_loss")); v != "" {
		req.StopLoss, err = strconv.ParseFloat(v, 64)
		if err != nil || !(req.StopLoss >= 0 && req.StopLoss <= maxBacktestStopLoss) {
			c.ResponseError(errors.New("stop_loss需在0到0.5之间"))
			return
		}
	}
	if v := strings.TrimSpace(c.Query("regime")); v != "" {
		req.Regime = strategy.Market(v)
		switch req.Regime {
		case regimeAll, strategy.MarketBull, strategy.MarketRange, strategy.MarketBear:
		default:
			c.ResponseError(errors.New("regime只能是all、bull、range或bear"))
			return
		}
	}
	for _, code := range strings.Split(c.Query("setup"), ",") {
		if code = strings.TrimSpace(code); code != "" && code != setupAll {
			req.Setups = append(req.Setups, strategy.ReasonCode(code))
		}
	}
	if v := strings.TrimSpace(c.Query("direction")); v != "" {
		req.Direction = strategy.Direction(v)
		switch req.Direction {
		case strategy.DirectionBoth, strategy.DirectionLong, strategy.DirectionShort:
		default:
			c.ResponseError(errors.New("direction只能是both、long或short"))
			return
		}
	}
	for _, key := range strings.Split(c.Query("options"), ",") {
		if key = strings.TrimSpace(key); key != "" {
			req.Options[key] = true
		}
	}

	// 策略指标在含预热数据的完整K线上计算，从区间内第一根开始交易
	klines, start, err := o.loadDailyKlinesWithWarmup(q.symbol, q.startTime, q.endTime, s.Info().WarmupBars)
	if err != nil {
		o.Error("策略回测查询K线失败", zap.String("symbol", q.symbol), zap.Error(err))
		c.ResponseError(errors.New("策略回测失败"))
		return
	}
	resp, err := RunBacktest(klines, start, req)
	if err != nil {
		c.ResponseError(err)
		return
	}
	c.Response(resp)
}

func toCandles(klines []*Kline) []strategy.Candle {
	candles := make([]strategy.Candle, len(klines))
	for i, k := range klines {
		candles[i] = strategy.Candle{
			Time: k.StartTime, Open: k.OpenPrice, High: k.HighPrice, Low: k.LowPrice, Close: k.ClosePrice, Volume: k.BaseVolume,
		}
	}
	return candles
}

// heldOutcome 单独跟一个信号的结果：卖点，以及还没卖出时的浮动收益率
func heldOutcome(r strategy.Result) (exit *heldExitResp, holdRate *float64) {
	if len(r.Trades) == 2 {
		t := r.Trades[1]
		return &heldExitResp{
			Action: t.Action, ReasonCode: t.ReasonCode, Reason: t.Reason, SignalTime: t.SignalTime,
			Time: &t.Time, Price: &t.Price, ProfitRate: &t.ProfitRate,
		}, nil
	}
	if !r.Summary.Holding {
		return nil, nil // 最后一天才出的信号，还没成交
	}
	if len(r.Pending) > 0 {
		p := r.Pending[0]
		exit = &heldExitResp{Action: p.Action, ReasonCode: p.Code, Reason: p.Reason, SignalTime: p.SignalTime}
	}
	return exit, &r.Summary.FloatingProfitRate
}

// RunBacktest 在已加载的日线上运行回测；klines 按时间升序且含预热数据，从下标 start 开始交易
func RunBacktest(klines []*Kline, start int, req BacktestRequest) (*BacktestResponse, error) {
	s, ok := strategy.Get(req.StrategyID)
	if !ok {
		return nil, fmt.Errorf("策略 %s 不存在", req.StrategyID)
	}
	info := s.Info()
	params := strategy.Params{FeeRate: req.FeeRate, StopRate: req.StopLoss, ShortRate: req.ShortRate, FundingRate: req.FundingRate, Direction: req.Direction, Shared: req.Shared, Options: map[string]bool{}}
	regime := regimeAll
	if req.Regime != "" && req.Regime != regimeAll && info.Market == strategy.MarketAuto {
		regime, params.EntryMarket = req.Regime, req.Regime
	}
	setups := []strategy.ReasonCode{}
	if info.Market == strategy.MarketAuto {
		for _, code := range req.Setups {
			if _, ok := info.EntryTypes[code]; !ok {
				return nil, fmt.Errorf("没有 %s 这类单子", code)
			}
		}
		for _, g := range info.Setups { // 按规则表的顺序，并去重
			for _, x := range g.Setups {
				if slices.Contains(req.Setups, x.Code) {
					setups = append(setups, x.Code)
				}
			}
		}
		params.EntryCodes = setups
	}
	for code, label := range strategy.EngineReasonLabels {
		info.ReasonLabels[code] = label // Info 每次返回新的 map，可直接补充
	}
	for _, opt := range info.Options {
		params.Options[opt.Key] = req.Options[opt.Key] // 只接受策略定义的开关
	}

	candles := toCandles(klines)
	var books []strategy.Book
	mode := capitalSeparate
	if req.Shared {
		mode = capitalShared
		books = strategy.BacktestShared(s, candles, start, req.Capital, params)
	} else {
		books = strategy.BacktestBooks(s, candles, start, req.LongCapital, req.ShortCapital, params)
	}
	result := strategy.MergeBooks(books)

	resp := &BacktestResponse{
		StrategyID:      info.ID,
		Strategy:        info.Name,
		Market:          info.Market,
		MarketLabel:     info.MarketLabel,
		Notes:           info.Notes,
		Rules:           s.Rules(params),
		Options:         params.Options,
		ReasonLabels:    info.ReasonLabels,
		EntryTypes:      info.EntryTypes,
		IndicatorLabels: info.Indicators,
		Symbol:          req.Symbol,
		StartTime:       req.StartTime,
		EndTime:         req.EndTime,
		Trades:          make([]*backtestTradeResp, len(result.Trades)),
		Summary:         backtestSummaryResp(result.Summary),
		Regimes:         []regimeSegmentResp{},
		Books:           []backtestBookResp{},
		CapitalMode:     mode,
		PendingSignals:  []pendingSignalResp{},
		HeldSignals:     []heldSignalResp{},
		Direction:       req.Direction,
		Regime:          regime,
		Setups:          setups,
		StopLoss:        req.StopLoss,
	}
	for _, b := range books {
		resp.Books = append(resp.Books, backtestBookResp{Side: b.Direction, Summary: backtestSummaryResp(b.Result.Summary)})
	}
	for _, seg := range strategy.RegimeSegments(candles, start) {
		first, last := candles[seg.StartIndex], candles[seg.EndIndex]
		resp.Regimes = append(resp.Regimes, regimeSegmentResp{
			Regime:     seg.Market,
			Label:      strategy.MarketLabels[seg.Market],
			StartTime:  first.Time,
			EndTime:    last.Time,
			Days:       seg.EndIndex - seg.StartIndex + 1,
			ChangeRate: last.Close/first.Open - 1,
		})
	}
	for i, t := range result.Trades {
		tr := &backtestTradeResp{
			Action:     t.Action,
			Time:       t.Time,
			SignalTime: t.SignalTime,
			Price:      t.Price,
			Quantity:   t.Quantity,
			Amount:     t.Amount,
			Fee:        t.Fee,
			Interest:   t.Interest,
			Funding:    t.Funding,
			ReasonCode: t.ReasonCode,
			Reason:     t.Reason,
			Indicators: t.Indicators,
			Plan:       t.Plan,
		}
		if !t.Action.IsEntry() {
			profit, rate := t.Profit, t.ProfitRate
			tr.Profit, tr.ProfitRate = &profit, &rate
		}
		resp.Trades[i] = tr
	}
	for _, p := range result.Pending {
		resp.PendingSignals = append(resp.PendingSignals, pendingSignalResp{
			Action: p.Action, ReasonCode: p.Code, Reason: p.Reason, SignalTime: p.SignalTime, Indicators: p.Indicators, Plan: p.Plan,
		})
	}
	signals := strategy.EntrySignals(s.Prepare(candles, params), candles, start, params.StopRate)
	follow := s.Prepare(candles, params)
	for _, b := range books {
		for _, h := range strategy.HeldSignals(b, candles, signals) {
			r := heldSignalResp{
				Action: h.Signal.Action, ReasonCode: h.Signal.Code, Reason: h.Signal.Reason,
				SignalTime: candles[h.Index].Time, Days: h.Days, Plan: h.Plan,
			}
			r.Exit, r.HoldRate = heldOutcome(strategy.FollowSignal(follow, candles, h.DailySignal, params))
			resp.HeldSignals = append(resp.HeldSignals, r)
		}
	}
	slices.SortStableFunc(resp.HeldSignals, func(a, b heldSignalResp) int { return cmp.Compare(a.SignalTime, b.SignalTime) })
	return resp, nil
}
