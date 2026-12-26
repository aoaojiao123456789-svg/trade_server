package strategy

import "testing"

func TestCandlePattern(t *testing.T) {
	// 前 14 根振幅都是 10，最后两根由用例给出
	for _, tc := range []struct {
		name       string
		prev, last Candle
		want       string
	}{
		{"长上影", Candle{Open: 100, High: 105, Low: 95, Close: 100}, Candle{Open: 100, High: 110, Low: 99, Close: 102}, "长上影"},
		{"上影不到实体 2 倍", Candle{Open: 100, High: 105, Low: 95, Close: 100}, Candle{Open: 100, High: 109, Low: 100, Close: 104}, ""},
		{"上下影都长", Candle{Open: 100, High: 105, Low: 95, Close: 100}, Candle{Open: 100, High: 106, Low: 96, Close: 100}, ""},
		{"长下影不是看跌形态", Candle{Open: 100, High: 105, Low: 95, Close: 100}, Candle{Open: 100, High: 101, Low: 90, Close: 99}, ""},
		{"看跌吞没", Candle{Open: 98, High: 104, Low: 96, Close: 102}, Candle{Open: 103, High: 104, Low: 95, Close: 96}, "看跌吞没"},
		{"前一天收阴不算吞没", Candle{Open: 102, High: 104, Low: 96, Close: 98}, Candle{Open: 103, High: 104, Low: 95, Close: 96}, ""},
		{"没有跌破前一天开盘", Candle{Open: 98, High: 104, Low: 96, Close: 102}, Candle{Open: 105, High: 106, Low: 97, Close: 98}, ""},
		{"实体太小", Candle{Open: 100, High: 105, Low: 95, Close: 101}, Candle{Open: 101, High: 102, Low: 96, Close: 99}, ""},
		{"没有波动", Candle{Open: 100, High: 100, Low: 100, Close: 100}, Candle{Open: 100, High: 100, Low: 100, Close: 100}, ""},
	} {
		c := make([]Candle, 14, 16)
		for i := range c {
			c[i] = Candle{Open: 100, High: 105, Low: 95, Close: 100}
		}
		c = append(c, tc.prev, tc.last)
		if got := bearishPattern(c, 15); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
		// 价格上下翻转后，应得到对应的看涨形态
		for i, k := range c {
			c[i] = Candle{Open: 200 - k.Open, High: 200 - k.Low, Low: 200 - k.High, Close: 200 - k.Close}
		}
		mirror := map[string]string{"": "", "长上影": "长下影", "看跌吞没": "看涨吞没"}[tc.want]
		if got := bullishPattern(c, 15); got != mirror {
			t.Errorf("%s 翻转后: %q, want %q", tc.name, got, mirror)
		}
	}
	// 历史不足 14 根时只判断长上影
	short := []Candle{{Open: 98, High: 104, Low: 96, Close: 102}, {Open: 103, High: 104, Low: 95, Close: 96}}
	if got := bearishPattern(short, 1) + bearishPattern(short, 0); got != "" {
		t.Errorf("历史不足时不应判断吞没: %q", got)
	}
}
