//go:build js && wasm

package appdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strconv"
	"sync"
	"syscall/js"
	"time"
)

type Handle struct{ *sql.DB }
type webDriver struct{}
type webConn struct {
	worker js.Value
	failed bool
}
type webTx struct{ *webConn }
type webRows struct {
	columns []string
	rows    js.Value
	i       int
}
type webResult struct{ changes, id int64 }

var OpenBrowser = sync.OnceValue(func() *Handle {
	sql.Register("wa-sqlite", webDriver{})
	db, err := sql.Open("wa-sqlite", "reignhub.db")
	if err != nil {
		panic(err)
	}
	db.SetMaxOpenConns(1)
	return &Handle{db}
})

// Path and Open keep the application database boundary identical on native
// and browser builds. Browser storage is backed by the shared wa-sqlite
// connection, so the path is an opaque compatibility value and does not map to
// a local file.
func Path(_ string) string { return "reignhub.db" }

func Open(_ string) (*Handle, error) { return OpenBrowser(), nil }

// Native callers close short-lived handles after each operation. The browser
// handle is a process-wide connection and must remain open for the lifetime of
// the page.
func (h *Handle) Close() error { return nil }

func (webDriver) Open(string) (driver.Conn, error) {
	w := js.Global().Get("Worker").New("./sqlite-worker.mjs", map[string]any{"type": "module"})
	c := &webConn{worker: w}
	if _, err := c.run(context.Background(), schema, nil); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}
func (c *webConn) Close() error  { c.worker.Call("terminate"); return nil }
func (c *webConn) IsValid() bool { return !c.failed }
func (*webConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("use parameterized queries directly")
}
func (c *webConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}
func (c *webConn) BeginTx(ctx context.Context, o driver.TxOptions) (driver.Tx, error) {
	q := "BEGIN IMMEDIATE"
	if o.ReadOnly {
		q = "BEGIN"
	}
	_, err := c.run(ctx, q, nil)
	if err != nil {
		return nil, err
	}
	return webTx{c}, nil
}
func (t webTx) Commit() error {
	_, e := t.run(context.Background(), "COMMIT", nil)
	if e != nil {
		t.failed = true
	}
	return e
}
func (t webTx) Rollback() error {
	_, e := t.run(context.Background(), "ROLLBACK", nil)
	if e != nil {
		t.failed = true
	}
	return e
}
func (c *webConn) run(ctx context.Context, q string, args []driver.NamedValue) (js.Value, error) {
	if err := ctx.Err(); err != nil {
		return js.Undefined(), err
	}
	if c.failed {
		return js.Undefined(), errors.New("SQLite worker unavailable")
	}
	params := make([]any, len(args))
	for i, a := range args {
		switch v := a.Value.(type) {
		case int64:
			params[i] = map[string]any{"int64": strconv.FormatInt(v, 10)}
		case []byte:
			if v != nil {
				b := js.Global().Get("Uint8Array").New(len(v))
				js.CopyBytesToJS(b, v)
				params[i] = b
			}
		default:
			params[i] = v
		}
	}
	done := make(chan js.Value, 1)
	reply := js.FuncOf(func(_ js.Value, a []js.Value) any {
		select {
		case done <- a[0].Get("data"):
		default:
		}
		return nil
	})
	c.worker.Set("onmessage", reply)
	c.worker.Set("onerror", reply)
	c.worker.Set("onmessageerror", reply)
	defer func() {
		for _, name := range []string{"onmessage", "onerror", "onmessageerror"} {
			c.worker.Set(name, js.Null())
		}
		reply.Release()
	}()
	c.worker.Call("postMessage", map[string]any{"sql": q, "args": params})
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		c.failed = true
		c.Close()
		return js.Undefined(), ctx.Err()
	case <-timer.C:
		c.failed = true
		c.Close()
		return js.Undefined(), errors.New("SQLite worker timeout")
	case v := <-done:
		if !v.Truthy() {
			c.failed = true
			return v, errors.New("SQLite worker failed to start")
		}
		if e := v.Get("error"); e.Truthy() {
			return v, errors.New(e.String())
		}
		return v, nil
	}
}
func (c *webConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	v, e := c.run(ctx, q, args)
	if e != nil {
		return nil, e
	}
	id, _ := strconv.ParseInt(v.Get("id").String(), 10, 64)
	return webResult{int64(v.Get("changes").Int()), id}, nil
}
func (r webResult) RowsAffected() (int64, error) { return r.changes, nil }
func (r webResult) LastInsertId() (int64, error) { return r.id, nil }
func (c *webConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	v, e := c.run(ctx, q, args)
	if e != nil {
		return nil, e
	}
	columns := v.Get("columns")
	r := &webRows{rows: v.Get("rows"), columns: make([]string, columns.Length())}
	for i := range r.columns {
		r.columns[i] = columns.Index(i).String()
	}
	return r, nil
}
func (r *webRows) Columns() []string { return r.columns }
func (r *webRows) Close() error      { r.rows = js.Undefined(); return nil }
func (r *webRows) Next(values []driver.Value) error {
	if r.i >= r.rows.Length() {
		return io.EOF
	}
	row := r.rows.Index(r.i)
	r.i++
	for i := range values {
		v := row.Index(i)
		switch v.Type() {
		case js.TypeNull:
			values[i] = nil
		case js.TypeNumber:
			n := v.Float()
			if float64(int64(n)) == n {
				values[i] = int64(n)
			} else {
				values[i] = n
			}
		case js.TypeString:
			values[i] = v.String()
		case js.TypeObject:
			if s := v.Get("int64"); s.Truthy() {
				n, err := strconv.ParseInt(s.String(), 10, 64)
				if err != nil {
					return err
				}
				values[i] = n
			} else {
				b := make([]byte, v.Length())
				js.CopyBytesToGo(b, v)
				values[i] = b
			}
		default:
			return errors.New("unsupported SQLite column")
		}
	}
	return nil
}
