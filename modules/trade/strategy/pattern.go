package strategy

import "math"

const (
	patternATRBars    = 14   // 吞没形态比较实体大小用的平均振幅天数，不含当天
	patternShadowBody = 2.0  // 长影线至少是实体的倍数
	patternShadowPart = 0.5  // 长影线至少占全天振幅的比例
	patternOtherPart  = 0.25 // 另一侧影线最多占全天振幅的比例
	patternEngulfATR  = 0.5  // 吞没形态的实体至少是平均振幅的倍数，过滤掉窄幅波动
)

// bearishPattern 第 i 根K线是否为看跌形态，返回中文名，没有时为空：
//   - 长上影：上影线至少是实体的 2 倍、占全天振幅一半以上，且下影线不超过振幅的 1/4，说明冲高后被打回
//   - 看跌吞没：前一天收阳，当天收阴且收盘低于前一天开盘，实体大于近 14 天平均振幅的一半，说明卖方反扑
func bearishPattern(c []Candle, i int) string {
	return candlePattern(c, i, false)
}

// bullishPattern 第 i 根K线是否为看涨形态，与 bearishPattern 上下相反：长下影说明探底后被买回，看涨吞没说明买方反攻
func bullishPattern(c []Candle, i int) string {
	return candlePattern(c, i, true)
}

func candlePattern(c []Candle, i int, bull bool) string {
	k := c[i]
	body, span := math.Abs(k.Close-k.Open), k.High-k.Low
	upper, lower := k.High-math.Max(k.Open, k.Close), math.Min(k.Open, k.Close)-k.Low
	long, other, shadow, engulfName := upper, lower, "长上影", "看跌吞没"
	if bull {
		long, other, shadow, engulfName = lower, upper, "长下影", "看涨吞没"
	}
	if span > 0 && long >= patternShadowBody*body && long >= patternShadowPart*span && other <= patternOtherPart*span {
		return shadow
	}
	if engulfing(c, i, bull) {
		return engulfName
	}
	return ""
}

// engulfing 第 i 根K线是否为吞没形态，bull 为看涨吞没，否则为看跌吞没；同时带长影线也算
func engulfing(c []Candle, i int, bull bool) bool {
	if i < patternATRBars {
		return false
	}
	avg := 0.0
	for _, p := range c[i-patternATRBars : i] {
		avg += (p.High - p.Low) / patternATRBars
	}
	p, k := c[i-1], c[i]
	reversed := p.Close > p.Open && k.Close < p.Open && k.Close < k.Open
	if bull {
		reversed = p.Close < p.Open && k.Close > p.Open && k.Close > k.Open
	}
	return reversed && math.Abs(k.Close-k.Open) > patternEngulfATR*avg
}
