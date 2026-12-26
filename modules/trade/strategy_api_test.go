package openapi

import (
	"encoding/json"
	"math"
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
			StrategyID: info.ID, Symbol: "BTCUSDT", Capital: 1000, FeeRate: 0.001,
			Options: map[string]bool{"unknown_option": true},
		})
		if err != nil {
			t.Fatalf("%s: %v", info.ID, err)
		}
		if resp.StrategyID != info.ID || resp.Rules.Buy+resp.Rules.Short == "" || resp.MarketLabel == "" || len(resp.ReasonLabels) == 0 {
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
		for _, key := range []string{"strategy_id", "market", "rules", "options", "reason_labels", "entry_types", "indicator_labels", "trades", "summary", "pending_signals", "direction", "regime", "stop_loss", "notes", "regimes"} {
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
		"range_ema_macd": {strategy.ReasonRangeEMACrossUp: "趋势单", strategy.ReasonRangeOversold: "超跌单",
			strategy.ReasonRangeShortCross: "趋势空单"},
		"auto_regime": {strategy.ReasonBullTrendEntry: "牛市单", strategy.ReasonRangeEMACrossUp: "趋势单",
			strategy.ReasonRangeOversold: "超跌单", strategy.ReasonBearTrendEntry: "熊市空单",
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

func TestRunBacktestDirectionAndStop(t *testing.T) {
	klines := sineKlines(800)
	for _, tc := range []struct {
		dir   strategy.Direction
		entry strategy.Action
	}{{strategy.DirectionLong, strategy.ActionBuy}, {strategy.DirectionShort, strategy.ActionShort}} {
		resp, err := RunBacktest(klines, 320, BacktestRequest{
			StrategyID: "auto_regime", Capital: 1000, FeeRate: 0.001, Direction: tc.dir, StopLoss: 0.05, ShortRate: 0.1, FundingRate: 0.0002,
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

func TestRunBacktestRegime(t *testing.T) {
	klines := sineKlines(800)
	entries := 0
	for _, m := range []strategy.Market{"", strategy.MarketBull, strategy.MarketRange, strategy.MarketBear} {
		resp, err := RunBacktest(klines, 320, BacktestRequest{StrategyID: "auto_regime", Capital: 1000, Regime: m})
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
	if resp, err := RunBacktest(klines, 320, BacktestRequest{StrategyID: "bull_trend", Capital: 1000, Regime: strategy.MarketBear}); err != nil || resp.Regime != "all" {
		t.Errorf("子策略应忽略阶段筛选: %v", err)
	}
}

func TestRunBacktestUnknownStrategy(t *testing.T) {
	klines := sineKlines(400)
	for _, id := range []string{"not_exist", "bull_24x"} { // 24X 已删除
		if _, err := RunBacktest(klines, 150, BacktestRequest{StrategyID: id, Capital: 1000}); err == nil {
			t.Fatalf("%s: 不存在的策略应报错", id)
		}
	}
}
