package strategy

import (
	"math"
	"strings"
	"testing"
)

// planEval 在 shortEval 基础上给出固定的压力位
type planEval struct {
	shortEval
	lv EntryLevels
}

func (e *planEval) EntryLevels(int, ReasonCode) (EntryLevels, bool) { return e.lv, true }

func TestEntryPlan(t *testing.T) {
	long, short := Signal{Action: ActionBuy}, Signal{Action: ActionShort}
	fixed := func(target float64) EntryLevels {
		return EntryLevels{Target: target, TargetName: "布林上轨", Fixed: true, Fail: "跌回中轨"}
	}
	ref := func(target float64) EntryLevels {
		return EntryLevels{Target: target, TargetName: "前 60 天高低点", Fail: "均线交叉"}
	}
	for _, tc := range []struct {
		name  string
		sig   Signal
		lv    EntryLevels
		stop  float64
		ratio float64 // NaN 为算不出
		want  []string
	}{
		{"多单有固定目标", long, fixed(105), 0.1, 0.5, []string{"压力位：布林上轨 105.00，上方空间约 5.0%，到了就平仓", "认错位：跌回中轨；最坏跌到约 90.00 止损（10%）", "盈亏比：约 0.50（空间 5.0% ÷ 止损 10%）"}},
		{"多单仅参考", long, ref(120), 0.1, 2, []string{"参考，不是卖点", "跌到约 90.00", "越过后继续拿"}},
		{"空单方向相反", short, ref(80), 0.1, 2, []string{"支撑位：前 60 天高低点 80.00，下方空间约 20.0%", "最坏涨到约 110.00", "只算到支撑位"}},
		{"已到目标", long, fixed(100), 0.1, math.NaN(), []string{"已经到了布林上轨", "最坏跌到约 90.00", "算不出"}},
		{"多单创新高", long, ref(99), 0.1, math.NaN(), []string{"已越过前 60 天高低点，上方没有近期压力位", "认错位", "算不出"}},
		{"空单创新低", short, ref(101), 0.1, math.NaN(), []string{"下方没有近期支撑位", "认错位", "算不出"}},
		{"没有止损", long, fixed(105), 0, math.NaN(), []string{"压力位", "没有设止损", "没有设止损"}},
		{"数据不足", long, ref(math.NaN()), 0.1, math.NaN(), []string{"没有近期压力位", "认错位", "算不出"}},
	} {
		p := entryPlan(&planEval{lv: tc.lv}, 0, tc.sig, 100, tc.stop)
		if (p.Ratio == nil) != math.IsNaN(tc.ratio) || p.Ratio != nil && !near(*p.Ratio, tc.ratio) {
			t.Errorf("%s: ratio = %v", tc.name, p.Ratio)
		}
		if len(p.Lines) != 3 {
			t.Fatalf("%s: lines = %q", tc.name, p.Lines)
		}
		for i, w := range tc.want {
			if !strings.Contains(p.Lines[i], w) {
				t.Errorf("%s: 第 %d 行 = %q, want 包含 %q", tc.name, i+1, p.Lines[i], w)
			}
		}
	}
	if p := entryPlan(&planEval{}, 0, Signal{Action: ActionSell}, 100, 0.1); p != nil {
		t.Errorf("平仓不应有说明: %+v", p)
	}
	if p := entryPlan(&shortEval{}, 0, long, 100, 0.1); p != nil {
		t.Errorf("策略未提供时应为空: %+v", p)
	}
}

// 说明随开仓记录和待执行信号带出，平仓记录没有
func TestSimulatePlan(t *testing.T) {
	ev := &planEval{shortEval{shorts: map[int]bool{0: true, 3: true}, fakeEval: fakeEval{exits: map[int]bool{1: true}}}, EntryLevels{Target: 90}}
	res := Simulate(ev, bars(100, 100, 100, 100), 0, 1000, Params{StopRate: 0.1})
	if len(res.Trades) != 2 || res.Trades[0].Plan == nil || res.Trades[1].Plan != nil {
		t.Fatalf("trades = %+v", res.Trades)
	}
	if len(res.Pending) != 1 || res.Pending[0].Plan == nil {
		t.Errorf("pending = %+v", res.Pending)
	}
}

// 参考高低点只看信号当天之前的K线
func TestRecentHighLow(t *testing.T) {
	c := bars(100, 100, 100)
	c[0].High, c[0].Low, c[2].High, c[2].Low = 110, 80, 200, 1
	if h, l := recentHigh(c, 2), recentLow(c, 2); h != 110 || l != 80 {
		t.Errorf("high = %v, low = %v", h, l)
	}
	if !math.IsNaN(recentHigh(c, 0)) || !math.IsNaN(recentLow(c, 0)) {
		t.Error("没有历史时应为 NaN")
	}
	old := bars(make([]float64, planLevelBars+2)...)
	old[0].High = 999
	if h := recentHigh(old, planLevelBars+1); h == 999 {
		t.Error("超出天数的高点不应计入")
	}
}

// 规则表里的每一类单子都要给出认错条件和压力位名称
func TestEntryLevelsCoverAllSetups(t *testing.T) {
	const n = 400
	closes := make([]float64, n)
	for i := range closes {
		closes[i] = 100 + 10*math.Sin(float64(i)/9)
	}
	c := bars(closes...)
	total := 0
	for _, s := range autoRegimeSubs {
		ev := s.Prepare(c, Params{}).(Planner)
		for _, g := range s.Rules(Params{}).Groups {
			for _, setup := range g.Setups {
				total++
				if lv, ok := ev.EntryLevels(n-1, setup.Code); !ok || lv.TargetName == "" || lv.Fail == "" || strings.Contains(lv.Fail, "NaN") {
					t.Errorf("%s: %+v, %v", setup.Label, lv, ok)
				}
			}
		}
		if _, ok := ev.EntryLevels(n-1, "none"); ok {
			t.Error("未知的单子不应有说明")
		}
	}
	if total != 7 {
		t.Errorf("共 %d 类单子", total)
	}
}
