package strategy

import (
	"fmt"
	"math"
)

// EntryLevels 开仓信号当天的压力位（空单为支撑位）和认错条件，由各策略给出
type EntryLevels struct {
	Target     float64 // 压力位；空单为支撑位
	TargetName string
	Fixed      bool   // 到 Target 附近就平仓；false 表示仅供参考，到了也不平
	Fail       string // 止损以外的认错条件
}

// Planner 能给出压力位和认错条件的策略实现此接口。只用来生成说明，不影响买卖
type Planner interface {
	EntryLevels(i int, code ReasonCode) (EntryLevels, bool)
}

// Plan 开仓说明里的压力位、认错位、盈亏比，按信号当天收盘价估算（次日开盘成交，价格几乎相同）
type Plan struct {
	Lines []string `json:"lines"`
	Ratio *float64 `json:"ratio"` // 盈亏比 = 到压力位的空间 / 止损比例，算不出时为空
}

// planLevelBars 没有固定目标的单子，用之前这么多天的最高价（空单为最低价）作参考压力位
const planLevelBars = regimeExtremeBars

// entryPlan 第 i 根K线收盘产生开仓信号 sig 时的说明，策略未提供压力位时为空
func entryPlan(ev Evaluator, i int, sig Signal, close, stopRate float64) *Plan {
	p, ok := ev.(Planner)
	if !ok || !sig.Action.IsEntry() {
		return nil
	}
	lv, ok := p.EntryLevels(i, sig.Code)
	if !ok {
		return nil
	}
	// 空单的方向相反：目标在下方，止损在上方
	dir, level, side, stopVerb := 1.0, "压力位", "上方", "跌"
	if sig.Action == ActionShort {
		dir, level, side, stopVerb = -1, "支撑位", "下方", "涨"
	}
	plan := &Plan{}
	room := dir * (lv.Target/close - 1)
	hasRoom := room > 0 // 数据不足（NaN）时也按没有空间处理

	switch {
	case hasRoom && lv.Fixed:
		plan.add("%s：%s %.2f，%s空间约 %.1f%%，到了就平仓", level, lv.TargetName, lv.Target, side, room*100)
	case hasRoom:
		plan.add("%s：%s %.2f，%s空间约 %.1f%%（参考，不是卖点）", level, lv.TargetName, lv.Target, side, room*100)
	case lv.Fixed:
		plan.add("%s：已经到了%s，没有剩余空间", level, lv.TargetName)
	default:
		plan.add("%s：已越过%s，%s没有近期%s", level, lv.TargetName, side, level)
	}

	if stopRate > 0 {
		plan.add("认错位：%s；最坏%s到约 %.2f 止损（%s）", lv.Fail, stopVerb, close*(1-dir*stopRate), percent(stopRate))
	} else {
		plan.add("认错位：%s；没有设止损", lv.Fail)
	}

	switch {
	case !hasRoom:
		plan.add("盈亏比：%s没有可参考的空间，算不出", side)
	case stopRate <= 0:
		plan.add("盈亏比：没有设止损，最多亏多少不确定，算不出")
	default:
		ratio := room / stopRate
		plan.Ratio = &ratio
		text := fmt.Sprintf("盈亏比：约 %.2f（空间 %.1f%% ÷ 止损 %s）", ratio, room*100, percent(stopRate))
		if !lv.Fixed {
			text += fmt.Sprintf("，只算到%s，越过后继续拿", level)
		}
		plan.Lines = append(plan.Lines, text)
	}
	return plan
}

func (p *Plan) add(format string, args ...any) {
	p.Lines = append(p.Lines, fmt.Sprintf(format, args...))
}

// recentHigh 第 i 根之前 planLevelBars 根K线的最高价，不含当天：当天创新高就算已经越过压力位
func recentHigh(c []Candle, i int) float64 {
	high := math.NaN()
	for _, k := range c[max(i-planLevelBars, 0):i] {
		if !(k.High <= high) {
			high = k.High
		}
	}
	return high
}

// recentLow 第 i 根之前 planLevelBars 根K线的最低价，不含当天
func recentLow(c []Candle, i int) float64 {
	low := math.NaN()
	for _, k := range c[max(i-planLevelBars, 0):i] {
		if !(k.Low >= low) {
			low = k.Low
		}
	}
	return low
}

func highLevels(c []Candle, i int, fail string) EntryLevels {
	return EntryLevels{Target: recentHigh(c, i), TargetName: fmt.Sprintf("前 %d 天最高价", planLevelBars), Fail: fail}
}

func lowLevels(c []Candle, i int, fail string) EntryLevels {
	return EntryLevels{Target: recentLow(c, i), TargetName: fmt.Sprintf("前 %d 天最低价", planLevelBars), Fail: fail}
}
