package openapi

import (
	"errors"
	"strings"
	"time"

	"github.com/TangSengDaoDao/TangSengDaoDaoServerLib/pkg/wkhttp"
	"go.uber.org/zap"
)

// positionReq 各写接口共用的参数，时间均为毫秒时间戳
type positionReq struct {
	Symbol     string  `json:"symbol"`
	ID         int64   `json:"id"`
	Side       string  `json:"side"` // long / short
	SignalTime int64   `json:"signal_time"`
	Time       int64   `json:"time"` // 成交时间
	Price      float64 `json:"price"`
	Quantity   float64 `json:"quantity"`
	Note       string  `json:"note"`
}

func positionSymbol(s string) string {
	if s = strings.ToUpper(strings.TrimSpace(s)); s != "" {
		return s
	}
	return klineSymbols[0]
}

func (o *OpenAPI) loadPositionBook(symbol string) (*positionBook, error) {
	klines, err := o.loadKlines(symbol)
	if err != nil {
		return nil, err
	}
	ps, err := o.positions.list(symbol)
	if err != nil {
		return nil, err
	}
	return newPositionBook(symbol, klines, ps), nil
}

// getPositions 我的持仓：最近的信号、持仓中、已平仓。参数: symbol(默认BTCUSDT)
func (o *OpenAPI) getPositions(c *wkhttp.Context) {
	o.respondPositions(c, positionSymbol(c.Query("symbol")))
}

func (o *OpenAPI) respondPositions(c *wkhttp.Context, symbol string) {
	b, err := o.loadPositionBook(symbol)
	if err != nil {
		o.Error("查询持仓失败", zap.String("symbol", symbol), zap.Error(err))
		c.ResponseError(errors.New("查询持仓失败，请看后台日志"))
		return
	}
	c.Response(b.view())
}

// changePosition 写接口的公共流程：校验后保存，返回最新的持仓页内容
func (o *OpenAPI) changePosition(change func(b *positionBook, r *positionReq) error) wkhttp.HandlerFunc {
	return func(c *wkhttp.Context) {
		var r positionReq
		if err := c.ShouldBindJSON(&r); err != nil {
			c.ResponseError(errors.New("参数格式错误"))
			return
		}
		r.Symbol = positionSymbol(r.Symbol)
		o.positionLock.Lock() // 先查后写，避免连点两次记成两笔
		defer o.positionLock.Unlock()
		b, err := o.loadPositionBook(r.Symbol)
		if err != nil {
			o.Error("查询持仓失败", zap.String("symbol", r.Symbol), zap.Error(err))
			c.ResponseError(errors.New("查询持仓失败，请看后台日志"))
			return
		}
		if err := change(b, &r); err != nil {
			c.ResponseError(err)
			return
		}
		o.respondPositions(c, r.Symbol)
	}
}

// save 保存新记录或更新已有记录；数据库错误只写日志，不返回给页面
func (o *OpenAPI) save(p *Position, err error) error {
	if err != nil {
		return err
	}
	if p.ID == 0 {
		err = o.positions.insert(p)
	} else {
		err = o.positions.update(p)
	}
	return o.saveError(err)
}

func (o *OpenAPI) saveError(err error) error {
	if err != nil {
		o.Error("保存持仓失败", zap.Error(err))
		return errors.New("保存失败，请看后台日志")
	}
	return nil
}

func (o *OpenAPI) routePositions(r *wkhttp.WKHttp) {
	now := func() int64 { return time.Now().UnixMilli() }
	r.GET("/v1/positions", o.getPositions)
	r.POST("/v1/positions/open", o.changePosition(func(b *positionBook, r *positionReq) error {
		return o.save(b.open(r.Side, r.SignalTime, r.Time, r.Price, r.Quantity, now()))
	}))
	r.POST("/v1/positions/close", o.changePosition(func(b *positionBook, r *positionReq) error {
		return o.save(b.close(r.ID, r.Time, r.Price, r.Note, now()))
	}))
	r.POST("/v1/positions/skip", o.changePosition(func(b *positionBook, r *positionReq) error {
		return o.save(b.skip(r.Side, r.SignalTime))
	}))
	r.POST("/v1/positions/reopen", o.changePosition(func(b *positionBook, r *positionReq) error {
		return o.save(b.reopen(r.ID))
	}))
	// 删除记录，用于记错了或撤销“不做”
	r.POST("/v1/positions/delete", o.changePosition(func(b *positionBook, r *positionReq) error {
		for _, p := range b.positions {
			if p.ID == r.ID {
				return o.saveError(o.positions.remove(p.ID))
			}
		}
		return errPositionMissing
	}))
}
