package openapi

import "errors"

// 实际持仓的状态
const (
	positionHolding = "holding" // 用户确认买入，还没平仓
	positionClosed  = "closed"  // 用户确认平仓
	positionSkipped = "skipped" // 用户看到信号后选择不做
)

// positionTableDDL 实际持仓表。启动时不执行各模块的 SQL 迁移（见 main.go 的 SetupNoSql），所以由本模块自己建
const positionTableDDL = "CREATE TABLE IF NOT EXISTS trade_position (" +
	"id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY," +
	"symbol VARCHAR(20) NOT NULL," +
	"side VARCHAR(10) NOT NULL COMMENT 'long 多单 / short 空单'," +
	"status VARCHAR(10) NOT NULL COMMENT 'holding 持仓中 / closed 已平仓 / skipped 不做'," +
	"code VARCHAR(40) NOT NULL COMMENT '开仓原因代码，决定平仓规则'," +
	"reason VARCHAR(500) NOT NULL DEFAULT '' COMMENT '信号当时的说明'," +
	"signal_time BIGINT NOT NULL COMMENT '信号日线的开盘时间，毫秒'," +
	"open_time BIGINT NOT NULL DEFAULT 0 COMMENT '实际开仓时间，毫秒'," +
	"open_price DECIMAL(28,10) NOT NULL DEFAULT 0," +
	"quantity DECIMAL(28,10) NOT NULL DEFAULT 0," +
	"close_time BIGINT NOT NULL DEFAULT 0 COMMENT '实际平仓时间，毫秒'," +
	"close_price DECIMAL(28,10) NOT NULL DEFAULT 0," +
	"note VARCHAR(200) NOT NULL DEFAULT '' COMMENT '平仓时的备注'," +
	"created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP," +
	"UNIQUE KEY uk_signal (symbol, side, signal_time)" +
	") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='用户确认的实际持仓'"

// Position trade_position 的一行。同一个信号只有一行：不做之后又买，会改成持仓
type Position struct {
	ID         int64
	Symbol     string
	Side       string
	Status     string
	Code       string
	Reason     string
	SignalTime int64
	OpenTime   int64
	OpenPrice  float64
	Quantity   float64
	CloseTime  int64
	ClosePrice float64
	Note       string
}

// positionStore 实际持仓的存取，测试时用内存实现
type positionStore interface {
	list(symbol string) ([]*Position, error) // 按信号时间升序
	insert(p *Position) error
	update(p *Position) error
	remove(id int64) error
}

var positionColumns = []string{"symbol", "side", "status", "code", "reason", "signal_time", "open_time", "open_price", "quantity", "close_time", "close_price", "note"}

func (d *DB) createPositionTable() error {
	_, err := d.session.Exec(positionTableDDL)
	return err
}

func (d *DB) list(symbol string) ([]*Position, error) {
	var ps []*Position
	_, err := d.session.Select(append([]string{"id"}, positionColumns...)...).From("trade_position").
		Where("symbol=?", symbol).OrderAsc("signal_time").OrderAsc("id").Load(&ps)
	return ps, err
}

func (d *DB) insert(p *Position) error {
	_, err := d.session.InsertInto("trade_position").Columns(positionColumns...).Record(p).Exec()
	return err
}

func (d *DB) update(p *Position) error {
	_, err := d.session.Update("trade_position").SetMap(map[string]interface{}{
		"status": p.Status, "code": p.Code, "reason": p.Reason, "open_time": p.OpenTime, "open_price": p.OpenPrice,
		"quantity": p.Quantity, "close_time": p.CloseTime, "close_price": p.ClosePrice, "note": p.Note,
	}).Where("id=?", p.ID).Exec()
	return err
}

func (d *DB) remove(id int64) error {
	r, err := d.session.DeleteFrom("trade_position").Where("id=?", id).Exec()
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err == nil && n == 0 {
		return errors.New("记录不存在")
	}
	return nil
}
