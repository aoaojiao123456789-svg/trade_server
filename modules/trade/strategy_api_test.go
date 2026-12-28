package openapi

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/TangSengDaoDao/TangSengDaoDaoServer/modules/trade/strategy"
)

// sineKlines 长短周期正弦叠加的日线，便于产生买卖信号（震荡市策略在长波上涨途中靠短波触发 EMA 金叉）
func sineKlines(n int) []*Kline {
	klines := make([]*Kline, n)
	for i := range klines {
		p := 100 + 15*math.Sin(float64(i)/20) + 5*math.Sin(float64(i)/3) + float64(i)*0.05
		klines[i] = &Kline{StartTime: int64(i) * dayMillis, Symbol: "BTCUSDT", OpenPrice: p - 0.5,
			HighPrice: p + 2, LowPrice: p - 2, ClosePrice: p, BaseVolume: 10 + float64(i%7)}
	}
	return klines
}

// allStrategies 全部策略，包括页面上不显示的子策略
func allStrategies(t *testing.T) []strategy.Info {
	t.Helper()
	var infos []strategy.Info
	for _, id := range []string{"auto_regime", "bull_trend", "bear_trend", "range_ema_macd"} {
		s, ok := strategy.Get(id)
		if !ok {
			t.Fatalf("缺少策略 %s", id)
		}
		infos = append(infos, s.Info())
	}
	return infos
}

func TestRunBacktestAllStrategies(t *testing.T) {
	klines := sineKlines(800)
	for _, info := range allStrategies(t) {
		resp, err := RunBacktest(klines, 320, BacktestRequest{
			StrategyID: info.ID, Symbol: "BTCUSDT", LongCapital: 1000, ShortCapital: 1000, FeeRate: 0.001,
			Options: map[string]bool{"unknown_option": true},
		})
		if err != nil {
			t.Fatalf("%s: %v", info.ID, err)
		}
		if resp.StrategyID != info.ID || len(resp.Rules.Groups) == 0 || resp.MarketLabel == "" || len(resp.ReasonLabels) == 0 {
			t.Errorf("%s: 元信息缺失 %+v", info.ID, resp)
		}
		if _, ok := resp.Options["unknown_option"]; ok {
			t.Errorf("%s: 不应接受策略未定义的开关", info.ID)
		}
		if len(resp.Trades) == 0 {
			t.Errorf("%s: 长短周期叠加的行情应产生交易", info.ID)
		}
		for _, tr := range resp.Trades {
			if _, ok := resp.ReasonLabels[tr.ReasonCode]; !ok {
				t.Errorf("%s: 原因 %s 缺少中文标签", info.ID, tr.ReasonCode)
			}
			if e := resp.EntryTypes[tr.ReasonCode]; tr.Action.IsEntry() && (e.Label == "" || e.Why == "") {
				t.Errorf("%s: 买入原因 %s 缺少开仓类型说明", info.ID, tr.ReasonCode)
			}
		}

		b, err := json.Marshal(resp)
		if err != nil {
			t.Fatalf("%s: %v", info.ID, err)
		}
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		days := 0
		for _, seg := range resp.Regimes {
			days += seg.Days
			if seg.Label == "" {
				t.Errorf("%s: 市场阶段缺少中文标签 %+v", info.ID, seg)
			}
		}
		if days != len(klines)-320 {
			t.Errorf("%s: 市场阶段应覆盖整个区间，实际 %d 天", info.ID, days)
		}
		for _, key := range []string{"strategy_id", "market", "rules", "options", "reason_labels", "entry_types", "indicator_labels", "trades", "summary", "pending_signals", "direction", "books", "capital_mode", "regime", "setups", "stop_loss", "notes", "regimes"} {
			if _, ok := m[key]; !ok {
				t.Errorf("%s: JSON 缺少字段 %s", info.ID, key)
			}
		}
	}
}

// 每个开仓原因都要有开仓类型；自适应策略应包含各阶段策略的全部类型
func TestEntryTypesCoverAllEntryReasons(t *testing.T) {
	want := map[string]map[strategy.ReasonCode]string{
		"bull_trend": {strategy.ReasonBullTrendEntry: "牛市单"},
		"bear_trend": {strategy.ReasonBearTrendEntry: "熊市空单"},
		"range_ema_macd": {strategy.ReasonRangeEMACrossUp: "趋势单", strategy.ReasonRangeOversold: "超跌单", strategy.ReasonRangeOversoldPat: "超跌形态单", strategy.ReasonRangeBreakout: "超跌突破单",
			strategy.ReasonRangeShortCross: "趋势空单"},
		"auto_regime": {strategy.ReasonBullTrendEntry: "牛市单", strategy.ReasonRangeEMACrossUp: "趋势单",
			strategy.ReasonRangeOversold: "超跌单", strategy.ReasonRangeOversoldPat: "超跌形态单", strategy.ReasonRangeBreakout: "超跌突破单", strategy.ReasonBearTrendEntry: "熊市空单",
			strategy.ReasonRangeShortCross: "趋势空单"},
	}
	for _, info := range allStrategies(t) {
		if len(info.EntryTypes) != len(want[info.ID]) {
			t.Errorf("%s: 买入类型 = %v", info.ID, info.EntryTypes)
		}
		for code, label := range want[info.ID] {
			if e := info.EntryTypes[code]; e.Label != label || e.Why == "" {
				t.Errorf("%s: %s 的买入类型 = %+v, want %s", info.ID, code, e, label)
			}
		}
	}
}

// 规则表里的单子要与开仓类型一一对应，且开仓、平仓条件齐全
func TestRuleSetupsMatchEntryTypes(t *testing.T) {
	for _, info := range allStrategies(t) {
		s, _ := strategy.Get(info.ID)
		seen := map[strategy.ReasonCode]bool{}
		for _, g := range s.Rules(strategy.Params{}).Groups {
			if g.Label == "" || g.When == "" {
				t.Errorf("%s: 阶段说明不全 %+v", info.ID, g)
			}
			for _, x := range g.Setups {
				if seen[x.Code] || x.Label != info.EntryTypes[x.Code].Label || len(x.Entry) == 0 || len(x.Exit) == 0 ||
					x.Side != strategy.DirectionLong && x.Side != strategy.DirectionShort {
					t.Errorf("%s: %+v", info.ID, x)
				}
				seen[x.Code] = true
			}
		}
		if len(seen) != len(info.EntryTypes) {
			t.Errorf("%s: 规则表有 %d 类单子，开仓类型有 %d 类", info.ID, len(seen), len(info.EntryTypes))
		}
	}
}

func TestRunBacktestDirectionAndStop(t *testing.T) {
	klines := sineKlines(800)
	for _, tc := range []struct {
		dir   strategy.Direction
		entry strategy.Action
	}{{strategy.DirectionLong, strategy.ActionBuy}, {strategy.DirectionShort, strategy.ActionShort}} {
		resp, err := RunBacktest(klines, 320, BacktestRequest{
			StrategyID: "auto_regime", LongCapital: 1000, ShortCapital: 1000, FeeRate: 0.001, Direction: tc.dir, StopLoss: 0.05, ShortRate: 0.1, FundingRate: 0.0002,
		})
		if err != nil || len(resp.Trades) == 0 {
			t.Fatalf("%s: err=%v 应有交易", tc.dir, err)
		}
		if resp.Direction != tc.dir || resp.StopLoss != 0.05 || resp.Rules.StopLoss == "" {
			t.Errorf("%s: 应返回本次的方向和止损: %+v", tc.dir, resp.Rules)
		}
		if short := tc.dir == strategy.DirectionShort; resp.Summary.ShortRate != 0.1 || (resp.Summary.TotalInterest > 0) != short ||
			resp.Summary.FundingRate != 0.0002 || (resp.Summary.TotalFunding > 0) != short {
			t.Errorf("%s: 只有空单应计利息和资金费: %+v", tc.dir, resp.Summary)
		}
		for i, tr := range resp.Trades {
			if tr.Action.IsEntry() != (i%2 == 0) || (i%2 == 0 && tr.Action != tc.entry) {
				t.Fatalf("%s: 第 %d 条操作为 %s", tc.dir, i, tr.Action)
			}
			if (tr.Profit != nil) == tr.Action.IsEntry() {
				t.Errorf("%s: 仅平仓应有收益 %+v", tc.dir, tr)
			}
		}
		if resp.ReasonLabels[strategy.ReasonStopLoss] == "" {
			t.Error("止损缺少中文标签")
		}
	}
}

func TestRunBacktestBooks(t *testing.T) {
	klines := sineKlines(800)
	run := func(d strategy.Direction, long, short float64) *BacktestResponse {
		resp, err := RunBacktest(klines, 320, BacktestRequest{StrategyID: "auto_regime", LongCapital: long, ShortCapital: short, Direction: d, FeeRate: 0.001})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	both, long, short := run(strategy.DirectionBoth, 1000, 3000), run(strategy.DirectionLong, 1000, 3000), run(strategy.DirectionShort, 1000, 3000)
	if len(both.Books) != 2 || both.Books[0].Side != "long" || both.Books[1].Side != "short" || len(long.Books) != 1 || len(short.Books) != 1 {
		t.Fatalf("books = %+v", both.Books)
	}
	// 合在一起看时，两本账与单独看完全一致
	if both.Books[0].Summary != long.Summary || both.Books[1].Summary != short.Summary || len(both.Trades) != len(long.Trades)+len(short.Trades) {
		t.Errorf("多空应互不影响")
	}
	if both.Summary.InitialCapital != 4000 || math.Abs(both.Summary.Equity-long.Summary.Equity-short.Summary.Equity) > 1e-9 {
		t.Errorf("summary = %+v", both.Summary)
	}
	// 改空单资金不影响多单
	if other := run(strategy.DirectionBoth, 1000, 500); other.Books[0].Summary != long.Summary || other.Books[1].Summary.InitialCapital != 500 {
		t.Errorf("空单资金不应影响多单: %+v", other.Books)
	}
}

// 持仓期间的新信号只供展示：都落在持仓期间，且与成交、待执行信号不重复
func TestRunBacktestHeldSignals(t *testing.T) {
	for _, shared := range []bool{false, true} {
		r, err := RunBacktest(sineKlines(900), 0, BacktestRequest{StrategyID: strategy.DefaultID, LongCapital: 1000, ShortCapital: 1000, Capital: 2000, Shared: shared, StopLoss: 0.1, Direction: strategy.DirectionBoth})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.HeldSignals) == 0 {
			t.Fatal("应有持仓期间的信号")
		}
		seen := map[strategy.Action]bool{}
		for i, x := range r.ClosePoints {
			seen[x.Action] = true
			if x.Action.IsEntry() || r.ReasonLabels[x.ReasonCode] == "" || i > 0 && x.SignalTime < r.ClosePoints[i-1].SignalTime {
				t.Errorf("卖点有误: %+v", x)
			}
			for _, tr := range r.Trades {
				if tr.Action == x.Action && tr.SignalTime == x.SignalTime {
					t.Errorf("已成交的平仓不应再列出: %+v", x)
				}
			}
		}
		if !seen[strategy.ActionSell] || !seen[strategy.ActionCover] {
			t.Errorf("平多、平空的卖点都应有: %v", seen)
		}
		types := r.EntryTypes
		for i, h := range r.HeldSignals {
			if types[h.ReasonCode].Label == "" || !h.Action.IsEntry() || h.Days < 1 || i > 0 && h.SignalTime < r.HeldSignals[i-1].SignalTime {
				t.Errorf("信号有误: %+v", h)
			}
			for _, x := range r.Trades {
				if x.Action == h.Action && x.SignalTime == h.SignalTime {
					t.Errorf("已成交的信号不应再列出: %+v", h)
				}
			}
		}
	}
}

func TestRunBacktestShared(t *testing.T) {
	klines := sineKlines(800)
	req := BacktestRequest{StrategyID: "auto_regime", LongCapital: 1000, ShortCapital: 1000, Capital: 5000, FeeRate: 0.001, Direction: strategy.DirectionBoth}
	sep, err := RunBacktest(klines, 320, req)
	if err != nil {
		t.Fatal(err)
	}
	req.Shared = true
	shared, err := RunBacktest(klines, 320, req)
	if err != nil {
		t.Fatal(err)
	}
	if sep.CapitalMode != "separate" || shared.CapitalMode != "shared" || sep.Rules.Execution == shared.Rules.Execution {
		t.Errorf("资金方式: %s / %s", sep.CapitalMode, shared.CapitalMode)
	}
	if len(shared.Books) != 1 || shared.Books[0].Side != strategy.DirectionBoth || shared.Books[0].Summary != shared.Summary || shared.Summary.InitialCapital != 5000 {
		t.Fatalf("books = %+v", shared.Books)
	}
	sides := map[strategy.Action]bool{}
	for i, tr := range shared.Trades {
		sides[tr.Action] = true
		if tr.Action.IsEntry() != (i%2 == 0) {
			t.Fatalf("同时只能持有一笔: 第 %d 条为 %s", i, tr.Action)
		}
	}
	if !sides[strategy.ActionBuy] || !sides[strategy.ActionShort] {
		t.Errorf("多空都应有交易: %v", sides)
	}
}

// 只开某一类单子：只出现该类单子，只有该方向的账，规则表也只剩这一类
func TestRunBacktestSetup(t *testing.T) {
	klines := sineKlines(800)
	run := func(id string, setups ...strategy.ReasonCode) (*BacktestResponse, error) {
		return RunBacktest(klines, 320, BacktestRequest{StrategyID: id, LongCapital: 1000, ShortCapital: 1000, Setups: setups})
	}
	auto, _ := strategy.Get("auto_regime")
	n := 0
	for _, g := range auto.Info().Setups {
		for _, x := range g.Setups {
			n++
			resp, err := run("auto_regime", x.Code)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(resp.Setups, []strategy.ReasonCode{x.Code}) || len(resp.Books) != 1 || resp.Books[0].Side != x.Side {
				t.Errorf("%s: setup = %s, books = %+v", x.Label, resp.Setups, resp.Books)
			}
			if gs := resp.Rules.Groups; len(gs) != 1 || len(gs[0].Setups) != 1 || gs[0].Setups[0].Code != x.Code {
				t.Errorf("%s: 规则表 = %+v", x.Label, gs)
			}
			for _, tr := range resp.Trades {
				if tr.Action.IsEntry() && tr.ReasonCode != x.Code {
					t.Errorf("%s: 混入了其他单子 %+v", x.Label, tr)
				}
			}
		}
	}
	if n != len(auto.Info().EntryTypes) {
		t.Errorf("可筛选的单子有 %d 类，开仓类型有 %d 类", n, len(auto.Info().EntryTypes))
	}
	if _, err := run("auto_regime", "no_such"); err == nil {
		t.Error("不存在的单子类型应报错")
	}
	// 不筛选，或策略不支持筛选时为空
	all, err := run("auto_regime")
	if err != nil || len(all.Setups) != 0 {
		t.Fatalf("%v %+v", err, all)
	}
	if resp, err := run("bull_trend", "no_such"); err != nil || len(resp.Setups) != 0 {
		t.Errorf("%v %+v", err, resp)
	}

	// 同时开几类：顺序不影响结果，重复的只算一次；多空都有时两本账都在
	pair := []strategy.ReasonCode{strategy.ReasonBullTrendEntry, strategy.ReasonBearTrendEntry}
	resp, err := run("auto_regime", pair[1], pair[0], pair[1])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resp.Setups, pair) || len(resp.Books) != 2 || len(resp.Rules.Groups) != 2 {
		t.Errorf("setups = %v, books = %d, groups = %d", resp.Setups, len(resp.Books), len(resp.Rules.Groups))
	}
	for _, tr := range resp.Trades {
		if tr.Action.IsEntry() && !slices.Contains(pair, tr.ReasonCode) {
			t.Errorf("混入了其他单子 %+v", tr)
		}
	}

	// 全部选上与不筛选完全一样
	var codes []strategy.ReasonCode
	for _, g := range auto.Info().Setups {
		for _, x := range g.Setups {
			codes = append(codes, x.Code)
		}
	}
	every, err := run("auto_regime", codes...)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(every.Trades, all.Trades) || !reflect.DeepEqual(every.Rules, all.Rules) {
		t.Error("全部选上应与不筛选一致")
	}
}

func TestRunBacktestRegime(t *testing.T) {
	klines := sineKlines(800)
	entries := 0
	for _, m := range []strategy.Market{"", strategy.MarketBull, strategy.MarketRange, strategy.MarketBear} {
		resp, err := RunBacktest(klines, 320, BacktestRequest{StrategyID: "auto_regime", LongCapital: 1000, ShortCapital: 1000, Regime: m})
		if err != nil {
			t.Fatal(err)
		}
		if m == "" {
			if resp.Regime != "all" || len(resp.Trades) == 0 {
				t.Errorf("默认应不限阶段: %s", resp.Regime)
			}
			continue
		}
		if resp.Regime != m {
			t.Errorf("regime = %s, want %s", resp.Regime, m)
		}
		prefix := "[" + strategy.MarketLabels[m] + "阶段]"
		for _, tr := range resp.Trades {
			if tr.Action.IsEntry() {
				entries++
				if !strings.HasPrefix(tr.Reason, prefix) {
					t.Errorf("%s: 不应在其他阶段开仓: %s", m, tr.Reason)
				}
			}
		}
	}
	if entries == 0 {
		t.Error("应有开仓")
	}
	// 子策略不区分阶段
	if resp, err := RunBacktest(klines, 320, BacktestRequest{StrategyID: "bull_trend", LongCapital: 1000, ShortCapital: 1000, Regime: strategy.MarketBear}); err != nil || resp.Regime != "all" {
		t.Errorf("子策略应忽略阶段筛选: %v", err)
	}
}

func TestRunBacktestUnknownStrategy(t *testing.T) {
	klines := sineKlines(400)
	for _, id := range []string{"not_exist", "bull_24x"} { // 24X 已删除
		if _, err := RunBacktest(klines, 150, BacktestRequest{StrategyID: id, LongCapital: 1000, ShortCapital: 1000}); err == nil {
			t.Fatalf("%s: 不存在的策略应报错", id)
		}
	}
}
