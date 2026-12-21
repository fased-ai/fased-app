package fasedscript

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

const (
	MaxStringBytes     = 1024
	MaxAllocBytes      = 16 * 1024 * 1024
	DefaultEvalTimeout = 2 * time.Second
)

type valKind int

const (
	valNull valKind = iota
	valFloat
	valBool
	valStr
	valSeriesFloat
	valSeriesBool
	valObject
	valArray
	valBuiltin
	valUserFunc
)

type userFunc struct {
	name    string
	params  []string
	body    *blockStmt
	closure *envScope
}

type val struct {
	kind valKind
	f    float64
	b    bool
	s    string
	sf   []float64
	sb   []bool
	obj  map[string]val
	arr  []val
	fn   string
	uf   *userFunc
}

type flowSignal struct {
	kind string // "return", "break", "continue"
	val  val
}

func (f flowSignal) Error() string {
	return fmt.Sprintf("uncaught %s control flow", f.kind)
}

type envScope struct {
	parent  *envScope
	vars    map[string]val
	consts  map[string]bool
	varDecl map[string]bool
}

func newScope(parent *envScope) *envScope {
	return &envScope{
		parent:  parent,
		vars:    make(map[string]val),
		consts:  make(map[string]bool),
		varDecl: make(map[string]bool),
	}
}

func (e *envScope) define(name string, v val, isConst bool, isVar ...bool) {
	e.vars[name] = v
	if isConst {
		e.consts[name] = true
	}
	if len(isVar) > 0 && isVar[0] {
		e.varDecl[name] = true
	}
}

func (e *envScope) isVar(name string) bool {
	for cur := e; cur != nil; cur = cur.parent {
		if _, ok := cur.vars[name]; ok {
			return cur.varDecl[name]
		}
	}
	return false
}

func (e *envScope) get(name string) (val, bool) {
	for cur := e; cur != nil; cur = cur.parent {
		if v, ok := cur.vars[name]; ok {
			return v, true
		}
	}
	return val{}, false
}

func (e *envScope) assign(name string, v val) error {
	for cur := e; cur != nil; cur = cur.parent {
		if _, ok := cur.vars[name]; ok {
			if cur.consts[name] {
				return fmt.Errorf("cannot reassign const variable %q", name)
			}
			cur.vars[name] = v
			return nil
		}
	}
	return fmt.Errorf("undefined variable %q", name)
}

type vm struct {
	ctx        context.Context
	candles    []marketdata.Candle
	barCount   int
	params     map[string]float64
	resolved   map[string]float64
	inputs     []InputSpec
	seenIn     map[string]bool
	plots      []PlotSeries
	signals    []SignalMarker
	strategy   StrategySpec
	warnings   []string
	steps      int
	allocBytes int
	callDepth  int
	htfDepth   int
	loopDepth  int
	barIndex   int
	recurName  string
	recurInit  val
	recurFloat []float64
	recurBool  []bool
	recurIsB   bool
}

func (m *vm) newChildScope(parent *envScope) (*envScope, error) {
	if err := m.chargeAlloc(128); err != nil {
		return nil, err
	}
	return newScope(parent), nil
}

// Eval executes an immutable compiled FasedScript Program against causal OHLCV bars
// with a bounded 2s safety deadline. Safe for concurrent calls across goroutines.
func (p *Program) Eval(candles []marketdata.Candle, params map[string]float64) (EvalResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), DefaultEvalTimeout)
	defer cancel()
	return p.EvalContext(ctx, candles, params)
}

// EvalContext executes an immutable compiled FasedScript Program with context cancellation/deadline support.
func (p *Program) EvalContext(ctx context.Context, candles []marketdata.Candle, params map[string]float64) (EvalResult, error) {
	if p == nil {
		return EvalResult{}, errors.New("nil FasedScript program")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return EvalResult{}, err
	}
	n := len(candles)
	if n == 0 {
		return EvalResult{}, errors.New("at least 1 candle required for evaluation")
	}
	if n > MaxCandles {
		return EvalResult{}, fmt.Errorf("candle count %d exceeds %d maximum", n, MaxCandles)
	}

	m := &vm{
		ctx:      ctx,
		candles:  candles,
		barCount: n,
		params:   params,
		resolved: make(map[string]float64),
		seenIn:   make(map[string]bool),
		barIndex: -1,
	}

	openS := make([]float64, n)
	highS := make([]float64, n)
	lowS := make([]float64, n)
	closeS := make([]float64, n)
	volS := make([]float64, n)
	buyVolS := make([]float64, n)
	sellVolS := make([]float64, n)
	deltaS := make([]float64, n)
	cvdS := make([]float64, n)
	tradesS := make([]float64, n)
	timeS := make([]float64, n)
	hl2S := make([]float64, n)
	hlc3S := make([]float64, n)
	ohlc4S := make([]float64, n)

	var runningCVD float64
	for i, c := range candles {
		openS[i] = c.Open
		highS[i] = c.High
		lowS[i] = c.Low
		closeS[i] = c.Close
		volS[i] = c.Volume
		bv := c.BuyVolume
		sv := c.SellVolume
		if bv == 0 && sv == 0 && c.Volume > 0 {
			span := c.High - c.Low
			ratio := 0.5
			if span > 1e-12 {
				ratio = (c.Close - c.Low) / span
				if ratio < 0 {
					ratio = 0
				} else if ratio > 1 {
					ratio = 1
				}
			}
			bv = c.Volume * ratio
			sv = c.Volume - bv
		}
		buyVolS[i] = bv
		sellVolS[i] = sv
		d := bv - sv
		deltaS[i] = d
		runningCVD += d
		cvdS[i] = runningCVD
		tradesS[i] = float64(c.Trades)
		timeS[i] = float64(c.Time)
		hl2S[i] = (c.High + c.Low) / 2.0
		hlc3S[i] = (c.High + c.Low + c.Close) / 3.0
		ohlc4S[i] = (c.Open + c.High + c.Low + c.Close) / 4.0
	}

	barIndexS := make([]float64, n)
	for i := range barIndexS {
		barIndexS[i] = float64(i)
	}
	root := newScope(nil)
	root.define("barIndex", val{kind: valSeriesFloat, sf: barIndexS}, true)
	root.define("open", val{kind: valSeriesFloat, sf: openS}, true)
	root.define("high", val{kind: valSeriesFloat, sf: highS}, true)
	root.define("low", val{kind: valSeriesFloat, sf: lowS}, true)
	root.define("close", val{kind: valSeriesFloat, sf: closeS}, true)
	root.define("volume", val{kind: valSeriesFloat, sf: volS}, true)
	root.define("buyVolume", val{kind: valSeriesFloat, sf: buyVolS}, true)
	root.define("sellVolume", val{kind: valSeriesFloat, sf: sellVolS}, true)
	root.define("delta", val{kind: valSeriesFloat, sf: deltaS}, true)
	root.define("cvd", val{kind: valSeriesFloat, sf: cvdS}, true)
	root.define("trades", val{kind: valSeriesFloat, sf: tradesS}, true)
	root.define("time", val{kind: valSeriesFloat, sf: timeS}, true)
	root.define("hl2", val{kind: valSeriesFloat, sf: hl2S}, true)
	root.define("hlc3", val{kind: valSeriesFloat, sf: hlc3S}, true)
	root.define("ohlc4", val{kind: valSeriesFloat, sf: ohlc4S}, true)
	root.define("barCount", val{kind: valFloat, f: float64(n)}, true)

	for _, name := range builtinNames {
		root.define(name, val{kind: valBuiltin, fn: name}, true)
	}
	root.define("Math", val{
		kind: valObject,
		obj: map[string]val{
			"abs":   {kind: valBuiltin, fn: "abs"},
			"min":   {kind: valBuiltin, fn: "min"},
			"max":   {kind: valBuiltin, fn: "max"},
			"sqrt":  {kind: valBuiltin, fn: "sqrt"},
			"log":   {kind: valBuiltin, fn: "log"},
			"pow":   {kind: valBuiltin, fn: "pow"},
			"round": {kind: valBuiltin, fn: "round"},
			"floor": {kind: valBuiltin, fn: "floor"},
			"ceil":  {kind: valBuiltin, fn: "ceil"},
		},
	}, true)

	for _, st := range p.stmts {
		if err := m.execStmt(st, root); err != nil {
			var sig flowSignal
			if errors.As(err, &sig) {
				if sig.kind == "return" {
					break
				}
				return EvalResult{}, fmt.Errorf("%s cannot be used outside a loop", sig.kind)
			}
			return EvalResult{}, err
		}
	}

	inputs := m.inputs
	if len(inputs) == 0 && len(p.Inputs) > 0 {
		inputs = append([]InputSpec(nil), p.Inputs...)
	}

	return EvalResult{
		Inputs:    inputs,
		Params:    m.resolved,
		Plots:     m.plots,
		Signals:   m.signals,
		Strategy:  m.strategy,
		StepsUsed: m.steps,
		Warnings:  m.warnings,
		BarCount:  n,
	}, nil
}

func (m *vm) step(cost int) error {
	m.steps += cost
	if m.steps%64 == 0 || cost >= 32 {
		if m.ctx != nil && m.ctx.Err() != nil {
			return m.ctx.Err()
		}
	}
	if m.steps > MaxEvalSteps {
		return fmt.Errorf("FasedScript execution exceeded %d step budget", MaxEvalSteps)
	}
	return nil
}

func (m *vm) chargeAlloc(bytes int) error {
	if bytes <= 0 {
		return nil
	}
	m.allocBytes += bytes
	if m.allocBytes > MaxAllocBytes {
		return fmt.Errorf("FasedScript allocation exceeded %d byte memory budget", MaxAllocBytes)
	}
	return nil
}

func (m *vm) atBar(v val, i int) val {
	switch v.kind {
	case valSeriesFloat:
		if i >= 0 && i < len(v.sf) {
			return val{kind: valFloat, f: v.sf[i]}
		}
		return val{kind: valFloat, f: math.NaN()}
	case valSeriesBool:
		if i >= 0 && i < len(v.sb) {
			return val{kind: valBool, b: v.sb[i]}
		}
		return val{kind: valBool, b: false}
	default:
		return v
	}
}

func (m *vm) recurAt(idx int) val {
	if m.recurIsB {
		if idx >= 0 && idx < len(m.recurBool) {
			return val{kind: valBool, b: m.recurBool[idx]}
		}
		if m.recurInit.kind == valSeriesBool && len(m.recurInit.sb) > 0 {
			return val{kind: valBool, b: m.recurInit.sb[0]}
		}
		if m.recurInit.kind == valSeriesFloat && len(m.recurInit.sf) > 0 {
			return val{kind: valBool, b: isFinite(m.recurInit.sf[0]) && m.recurInit.sf[0] != 0}
		}
		return val{kind: valBool, b: asScalarBool(m.recurInit)}
	}
	if idx >= 0 && idx < len(m.recurFloat) {
		return val{kind: valFloat, f: m.recurFloat[idx]}
	}
	if m.recurInit.kind == valSeriesFloat && len(m.recurInit.sf) > 0 {
		return val{kind: valFloat, f: m.recurInit.sf[0]}
	}
	if f, err := asScalarFloat(m.recurInit); err == nil {
		return val{kind: valFloat, f: f}
	}
	return val{kind: valFloat, f: math.NaN()}
}

func exprReferencesIdent(ex expr, name string) bool {
	if ex == nil {
		return false
	}
	switch e := ex.(type) {
	case *identExpr:
		return e.name == name
	case *unaryExpr:
		return exprReferencesIdent(e.rhs, name)
	case *binaryExpr:
		return exprReferencesIdent(e.lhs, name) || exprReferencesIdent(e.rhs, name)
	case *ternaryExpr:
		return exprReferencesIdent(e.cond, name) || exprReferencesIdent(e.t, name) || exprReferencesIdent(e.f, name)
	case *memberExpr:
		return exprReferencesIdent(e.obj, name)
	case *indexExpr:
		return exprReferencesIdent(e.obj, name) || exprReferencesIdent(e.idx, name)
	case *callExpr:
		if exprReferencesIdent(e.callee, name) {
			return true
		}
		for _, a := range e.args {
			if exprReferencesIdent(a, name) {
				return true
			}
		}
	case *arrayExpr:
		for _, el := range e.elems {
			if exprReferencesIdent(el, name) {
				return true
			}
		}
	case *objectExpr:
		for _, f := range e.fields {
			if exprReferencesIdent(f.val, name) {
				return true
			}
		}
	}
	return false
}

func (m *vm) execVarRecurrence(s *assignStmt, scope *envScope) error {
	initVal, ok := scope.get(s.name)
	if !ok {
		return fmt.Errorf("undefined variable %q", s.name)
	}
	n := m.barCount
	if err := m.chargeAlloc(n * 8); err != nil {
		return err
	}
	prevBar := m.barIndex
	prevName := m.recurName
	prevInit := m.recurInit
	prevF := m.recurFloat
	prevB := m.recurBool
	prevIsB := m.recurIsB
	defer func() {
		m.barIndex = prevBar
		m.recurName = prevName
		m.recurInit = prevInit
		m.recurFloat = prevF
		m.recurBool = prevB
		m.recurIsB = prevIsB
	}()

	isB := initVal.kind == valBool || initVal.kind == valSeriesBool
	m.recurName = s.name
	m.recurInit = initVal
	m.recurIsB = isB
	if isB {
		m.recurBool = make([]bool, n)
		m.recurFloat = nil
	} else {
		m.recurFloat = nanSlice(n)
		m.recurBool = nil
	}

	for i := 0; i < n; i++ {
		m.barIndex = i
		v, err := m.evalExpr(s.val, scope)
		if err != nil {
			return err
		}
		v = m.atBar(v, i)
		if i == 0 && !isB && v.kind == valBool {
			isB = true
			m.recurIsB = true
			m.recurBool = make([]bool, n)
			m.recurFloat = nil
		}
		if m.recurIsB {
			m.recurBool[i] = asScalarBool(v)
		} else {
			f, fErr := asScalarFloat(v)
			if fErr != nil {
				m.recurFloat[i] = math.NaN()
			} else {
				m.recurFloat[i] = f
			}
		}
	}

	if m.recurIsB {
		return scope.assign(s.name, val{kind: valSeriesBool, sb: m.recurBool})
	}
	return scope.assign(s.name, val{kind: valSeriesFloat, sf: m.recurFloat})
}

func (m *vm) execStmt(st stmt, scope *envScope) error {
	if err := m.step(1); err != nil {
		return err
	}
	switch s := st.(type) {
	case *varDeclStmt:
		v, err := m.evalExpr(s.init, scope)
		if err != nil {
			return err
		}
		scope.define(s.name, v, s.isConst, s.isVar)
		return nil

	case *assignStmt:
		if m.barIndex < 0 && m.loopDepth == 0 && scope.isVar(s.name) && exprReferencesIdent(s.val, s.name) {
			return m.execVarRecurrence(s, scope)
		}
		v, err := m.evalExpr(s.val, scope)
		if err != nil {
			return err
		}
		return scope.assign(s.name, v)

	case *blockStmt:
		child, err := m.newChildScope(scope)
		if err != nil {
			return err
		}
		for _, inner := range s.stmts {
			if err := m.execStmt(inner, child); err != nil {
				return err
			}
		}
		return nil

	case *ifStmt:
		cond, err := m.evalExpr(s.cond, scope)
		if err != nil {
			return err
		}
		if cond.kind == valSeriesBool || cond.kind == valSeriesFloat {
			return errors.New("if condition cannot be a bar series (causes look-ahead bias); use bar-wise ternary (cond ? a : b) or boolean operators (&& / ||)")
		}
		if asScalarBool(cond) {
			return m.execStmt(s.then, scope)
		}
		if s.els != nil {
			return m.execStmt(s.els, scope)
		}
		return nil

	case *forStmt:
		loopScope, err := m.newChildScope(scope)
		if err != nil {
			return err
		}
		if s.init != nil {
			if err := m.execStmt(s.init, loopScope); err != nil {
				return err
			}
		}
		m.loopDepth++
		defer func() { m.loopDepth-- }()
		for iters := 0; ; iters++ {
			if iters >= MaxLoopIters {
				return fmt.Errorf("line %d: for loop exceeded %d iteration limit", s.line, MaxLoopIters)
			}
			if err := m.step(1); err != nil {
				return err
			}
			if s.cond != nil {
				condVal, err := m.evalExpr(s.cond, loopScope)
				if err != nil {
					return err
				}
				if condVal.kind == valSeriesBool || condVal.kind == valSeriesFloat {
					return fmt.Errorf("line %d: for loop condition cannot be a bar series", s.line)
				}
				if !asScalarBool(condVal) {
					break
				}
			}
			if err := m.execStmt(s.body, loopScope); err != nil {
				var sig flowSignal
				if errors.As(err, &sig) {
					if sig.kind == "break" {
						break
					}
					if sig.kind == "continue" {
						goto runPost
					}
				}
				return err
			}
		runPost:
			if s.post != nil {
				if err := m.execStmt(s.post, loopScope); err != nil {
					return err
				}
			}
		}
		return nil

	case *fnDeclStmt:
		if existing, ok := scope.get(s.name); ok && existing.kind == valBuiltin {
			return fmt.Errorf("line %d: cannot overwrite builtin function %q", s.line, s.name)
		}
		scope.define(s.name, val{
			kind: valUserFunc,
			uf: &userFunc{
				name:    s.name,
				params:  s.params,
				body:    s.body,
				closure: scope,
			},
		}, true)
		return nil

	case *returnStmt:
		var retVal val
		if s.val != nil {
			var err error
			retVal, err = m.evalExpr(s.val, scope)
			if err != nil {
				return err
			}
		}
		return flowSignal{kind: "return", val: retVal}

	case *breakStmt:
		if m.loopDepth <= 0 {
			return fmt.Errorf("line %d: break cannot be used outside a for loop", s.line)
		}
		return flowSignal{kind: "break"}

	case *continueStmt:
		if m.loopDepth <= 0 {
			return fmt.Errorf("line %d: continue cannot be used outside a for loop", s.line)
		}
		return flowSignal{kind: "continue"}

	case *exprStmt:
		_, err := m.evalExpr(s.e, scope)
		return err

	default:
		return errors.New("unsupported statement")
	}
}

func (m *vm) evalExpr(ex expr, scope *envScope) (val, error) {
	if err := m.step(1); err != nil {
		return val{}, err
	}
	switch e := ex.(type) {
	case *literalExpr:
		switch e.kind {
		case "float":
			return val{kind: valFloat, f: e.f}, nil
		case "bool":
			return val{kind: valBool, b: e.b}, nil
		case "string":
			return val{kind: valStr, s: e.s}, nil
		default:
			return val{kind: valNull}, nil
		}

	case *identExpr:
		if m.barIndex >= 0 && m.recurName == e.name {
			return m.recurAt(m.barIndex - 1), nil
		}
		v, ok := scope.get(e.name)
		if !ok {
			return val{}, fmt.Errorf("line %d: undefined identifier %q", e.line, e.name)
		}
		return v, nil

	case *unaryExpr:
		rhs, err := m.evalExpr(e.rhs, scope)
		if err != nil {
			return val{}, err
		}
		if m.barIndex >= 0 {
			rhs = m.atBar(rhs, m.barIndex)
		}
		return m.evalUnary(e.op, rhs)

	case *binaryExpr:
		lhs, err := m.evalExpr(e.lhs, scope)
		if err != nil {
			return val{}, err
		}
		if m.barIndex >= 0 {
			lhs = m.atBar(lhs, m.barIndex)
		}
		// Short-circuit scalar boolean operators when possible
		if e.op == tokAnd && lhs.kind == valBool && !lhs.b {
			return val{kind: valBool, b: false}, nil
		}
		if e.op == tokOr && lhs.kind == valBool && lhs.b {
			return val{kind: valBool, b: true}, nil
		}
		rhs, err := m.evalExpr(e.rhs, scope)
		if err != nil {
			return val{}, err
		}
		if m.barIndex >= 0 {
			rhs = m.atBar(rhs, m.barIndex)
		}
		return m.evalBinary(e.op, lhs, rhs)

	case *ternaryExpr:
		cond, err := m.evalExpr(e.cond, scope)
		if err != nil {
			return val{}, err
		}
		if m.barIndex >= 0 {
			cond = m.atBar(cond, m.barIndex)
		}
		if cond.kind != valSeriesBool && cond.kind != valSeriesFloat {
			if asScalarBool(cond) {
				res, err := m.evalExpr(e.t, scope)
				if err != nil {
					return val{}, err
				}
				if m.barIndex >= 0 {
					return m.atBar(res, m.barIndex), nil
				}
				return res, nil
			}
			res, err := m.evalExpr(e.f, scope)
			if err != nil {
				return val{}, err
			}
			if m.barIndex >= 0 {
				return m.atBar(res, m.barIndex), nil
			}
			return res, nil
		}
		tVal, err := m.evalExpr(e.t, scope)
		if err != nil {
			return val{}, err
		}
		fVal, err := m.evalExpr(e.f, scope)
		if err != nil {
			return val{}, err
		}
		return m.evalVecTernary(cond, tVal, fVal)

	case *indexExpr:
		idxVal, err := m.evalExpr(e.idx, scope)
		if err != nil {
			return val{}, err
		}
		if m.barIndex >= 0 {
			idxVal = m.atBar(idxVal, m.barIndex)
		}
		idxF, err := asScalarFloat(idxVal)
		if err != nil || !isFinite(idxF) {
			return val{}, fmt.Errorf("line %d: index must be a finite integer", e.line)
		}
		idxInt := int(math.Round(idxF))
		if id, ok := e.obj.(*identExpr); ok && m.barIndex >= 0 && m.recurName == id.name {
			if idxInt < 0 {
				return val{}, fmt.Errorf("line %d: negative series index [%d] rejected (look-ahead bias forbidden)", e.line, idxInt)
			}
			if idxInt == 0 {
				return m.recurAt(m.barIndex - 1), nil
			}
			return m.recurAt(m.barIndex - idxInt), nil
		}
		objVal, err := m.evalExpr(e.obj, scope)
		if err != nil {
			return val{}, err
		}
		switch objVal.kind {
		case valSeriesFloat:
			if idxInt < 0 {
				return val{}, fmt.Errorf("line %d: negative series index [%d] rejected (look-ahead bias forbidden)", e.line, idxInt)
			}
			if idxInt > MaxCandles {
				return val{}, fmt.Errorf("line %d: series lookback [%d] exceeds %d bars", e.line, idxInt, MaxCandles)
			}
			if m.barIndex >= 0 {
				pos := m.barIndex - idxInt
				if pos >= 0 && pos < len(objVal.sf) {
					return val{kind: valFloat, f: objVal.sf[pos]}, nil
				}
				return val{kind: valFloat, f: math.NaN()}, nil
			}
			if err := m.chargeAlloc(len(objVal.sf) * 8); err != nil {
				return val{}, err
			}
			out, err := Shift(objVal.sf, idxInt)
			if err != nil {
				return val{}, fmt.Errorf("line %d: %w", e.line, err)
			}
			return val{kind: valSeriesFloat, sf: out}, nil

		case valSeriesBool:
			if idxInt < 0 {
				return val{}, fmt.Errorf("line %d: negative series index [%d] rejected (look-ahead bias forbidden)", e.line, idxInt)
			}
			if idxInt > MaxCandles {
				return val{}, fmt.Errorf("line %d: series lookback [%d] exceeds %d bars", e.line, idxInt, MaxCandles)
			}
			if m.barIndex >= 0 {
				pos := m.barIndex - idxInt
				if pos >= 0 && pos < len(objVal.sb) {
					return val{kind: valBool, b: objVal.sb[pos]}, nil
				}
				return val{kind: valBool, b: false}, nil
			}
			if err := m.chargeAlloc(len(objVal.sb)); err != nil {
				return val{}, err
			}
			out, err := ShiftBool(objVal.sb, idxInt)
			if err != nil {
				return val{}, fmt.Errorf("line %d: %w", e.line, err)
			}
			return val{kind: valSeriesBool, sb: out}, nil

		case valArray:
			if idxInt < 0 || idxInt >= len(objVal.arr) {
				return val{kind: valNull}, nil
			}
			return objVal.arr[idxInt], nil

		default:
			return val{}, fmt.Errorf("line %d: value is not indexable", e.line)
		}

	case *memberExpr:
		obj, err := m.evalExpr(e.obj, scope)
		if err != nil {
			return val{}, err
		}
		if obj.kind != valObject {
			return val{}, fmt.Errorf("line %d: cannot read property %q on non-object", e.line, e.prop)
		}
		if prop, ok := obj.obj[e.prop]; ok {
			return prop, nil
		}
		return val{kind: valNull}, nil

	case *arrayExpr:
		if err := m.chargeAlloc(maxIntVal(1, len(e.elems)) * 32); err != nil {
			return val{}, err
		}
		arr := make([]val, 0, len(e.elems))
		for _, el := range e.elems {
			ev, err := m.evalExpr(el, scope)
			if err != nil {
				return val{}, err
			}
			arr = append(arr, ev)
		}
		return val{kind: valArray, arr: arr}, nil

	case *objectExpr:
		if err := m.chargeAlloc(maxIntVal(1, len(e.fields)) * 64); err != nil {
			return val{}, err
		}
		obj := make(map[string]val, len(e.fields))
		for _, f := range e.fields {
			fv, err := m.evalExpr(f.val, scope)
			if err != nil {
				return val{}, err
			}
			obj[f.key] = fv
		}
		return val{kind: valObject, obj: obj}, nil

	case *callExpr:
		callee, err := m.evalExpr(e.callee, scope)
		if err != nil {
			return val{}, err
		}
		if callee.kind == valBuiltin && callee.fn == "htf" {
			return m.evalHTF(e.args, scope, e.line)
		}
		if callee.kind == valUserFunc && callee.uf != nil {
			args := make([]val, 0, len(e.args))
			for _, a := range e.args {
				av, aErr := m.evalExpr(a, scope)
				if aErr != nil {
					return val{}, aErr
				}
				args = append(args, av)
			}
			return m.callUserFunc(callee.uf, args, e.line)
		}
		if callee.kind != valBuiltin {
			return val{}, fmt.Errorf("line %d: expression is not callable", e.line)
		}
		args := make([]val, 0, len(e.args))
		for _, a := range e.args {
			av, err := m.evalExpr(a, scope)
			if err != nil {
				return val{}, err
			}
			args = append(args, av)
		}
		return m.callBuiltin(callee.fn, args)
	}

	return val{}, errors.New("unsupported expression")
}

func (m *vm) callUserFunc(uf *userFunc, args []val, line int) (val, error) {
	if m.callDepth >= MaxCallDepth {
		return val{}, fmt.Errorf("line %d: function %q exceeded %d call stack depth", line, uf.name, MaxCallDepth)
	}
	m.callDepth++
	defer func() { m.callDepth-- }()
	callScope, err := m.newChildScope(uf.closure)
	if err != nil {
		return val{}, err
	}
	for i, paramName := range uf.params {
		var argVal val
		if i < len(args) {
			argVal = args[i]
		} else {
			argVal = val{kind: valNull}
		}
		callScope.define(paramName, argVal, false)
	}
	if err := m.execStmt(uf.body, callScope); err != nil {
		var sig flowSignal
		if errors.As(err, &sig) {
			if sig.kind == "return" {
				return sig.val, nil
			}
			return val{}, fmt.Errorf("line %d: %s cannot escape function %q", line, sig.kind, uf.name)
		}
		return val{}, err
	}
	return val{kind: valNull}, nil
}

func inferBaseIntervalSec(candles []marketdata.Candle) int64 {
	if len(candles) < 2 {
		return 0
	}
	best := int64(0)
	limit := len(candles)
	if limit > 32 {
		limit = 32
	}
	for i := 1; i < limit; i++ {
		d := normalizeTimestampSec(candles[i].Time) - normalizeTimestampSec(candles[i-1].Time)
		if d > 0 && (best == 0 || d < best) {
			best = d
		}
	}
	return best
}

func (m *vm) evalHTF(args []expr, scope *envScope, line int) (val, error) {
	if m.barIndex >= 0 {
		return val{}, fmt.Errorf("line %d: htf() cannot be called inside per-bar var recurrence", line)
	}
	if m.htfDepth >= MaxHTFDepth {
		return val{}, fmt.Errorf("line %d: htf nesting depth exceeds maximum %d", line, MaxHTFDepth)
	}
	if len(args) < 2 {
		return val{}, fmt.Errorf("line %d: htf(timeframe, expr) requires 2 arguments", line)
	}
	tfVal, err := m.evalExpr(args[0], scope)
	if err != nil {
		return val{}, err
	}
	if tfVal.kind != valStr {
		return val{}, fmt.Errorf("line %d: htf timeframe must be a string (e.g. \"4h\")", line)
	}
	htfSec, ok := IntervalSeconds(tfVal.s)
	if !ok {
		return val{}, fmt.Errorf("line %d: unsupported htf timeframe %q", line, tfVal.s)
	}
	baseSec := inferBaseIntervalSec(m.candles)
	if baseSec > 0 && htfSec < baseSec {
		return val{}, fmt.Errorf("line %d: htf timeframe %q (%ds) cannot be lower than base interval (%ds)", line, tfVal.s, htfSec, baseSec)
	}
	htfCandles, bucketOfBar, err := ResampleCandlesCausal(m.candles, htfSec)
	if err != nil {
		return val{}, fmt.Errorf("line %d: %w", line, err)
	}
	if len(htfCandles) == 0 {
		return val{kind: valSeriesFloat, sf: nanSlice(m.barCount)}, nil
	}
	hn := len(htfCandles)
	if err := m.chargeAlloc(hn*8*8 + m.barCount*8); err != nil {
		return val{}, err
	}

	child := &vm{
		ctx:        m.ctx,
		candles:    htfCandles,
		barCount:   hn,
		params:     m.params,
		resolved:   make(map[string]float64),
		seenIn:     make(map[string]bool),
		steps:      m.steps,
		allocBytes: m.allocBytes,
		callDepth:  m.callDepth,
		htfDepth:   m.htfDepth + 1,
		barIndex:   -1,
	}
	childRoot := newScope(nil)
	openS := make([]float64, hn)
	highS := make([]float64, hn)
	lowS := make([]float64, hn)
	closeS := make([]float64, hn)
	volS := make([]float64, hn)
	buyVolS := make([]float64, hn)
	sellVolS := make([]float64, hn)
	deltaS := make([]float64, hn)
	cvdS := make([]float64, hn)
	tradesS := make([]float64, hn)
	timeS := make([]float64, hn)
	hl2S := make([]float64, hn)
	hlc3S := make([]float64, hn)
	ohlc4S := make([]float64, hn)
	barIndexS := make([]float64, hn)
	var runningCVD float64
	for i, c := range htfCandles {
		openS[i] = c.Open
		highS[i] = c.High
		lowS[i] = c.Low
		closeS[i] = c.Close
		volS[i] = c.Volume
		buyVolS[i] = c.BuyVolume
		sellVolS[i] = c.SellVolume
		d := c.BuyVolume - c.SellVolume
		deltaS[i] = d
		runningCVD += d
		cvdS[i] = runningCVD
		tradesS[i] = float64(c.Trades)
		timeS[i] = float64(c.Time)
		hl2S[i] = (c.High + c.Low) / 2.0
		hlc3S[i] = (c.High + c.Low + c.Close) / 3.0
		ohlc4S[i] = (c.Open + c.High + c.Low + c.Close) / 4.0
		barIndexS[i] = float64(i)
	}
	childRoot.define("barIndex", val{kind: valSeriesFloat, sf: barIndexS}, true)
	childRoot.define("open", val{kind: valSeriesFloat, sf: openS}, true)
	childRoot.define("high", val{kind: valSeriesFloat, sf: highS}, true)
	childRoot.define("low", val{kind: valSeriesFloat, sf: lowS}, true)
	childRoot.define("close", val{kind: valSeriesFloat, sf: closeS}, true)
	childRoot.define("volume", val{kind: valSeriesFloat, sf: volS}, true)
	childRoot.define("buyVolume", val{kind: valSeriesFloat, sf: buyVolS}, true)
	childRoot.define("sellVolume", val{kind: valSeriesFloat, sf: sellVolS}, true)
	childRoot.define("delta", val{kind: valSeriesFloat, sf: deltaS}, true)
	childRoot.define("cvd", val{kind: valSeriesFloat, sf: cvdS}, true)
	childRoot.define("trades", val{kind: valSeriesFloat, sf: tradesS}, true)
	childRoot.define("time", val{kind: valSeriesFloat, sf: timeS}, true)
	childRoot.define("hl2", val{kind: valSeriesFloat, sf: hl2S}, true)
	childRoot.define("hlc3", val{kind: valSeriesFloat, sf: hlc3S}, true)
	childRoot.define("ohlc4", val{kind: valSeriesFloat, sf: ohlc4S}, true)
	childRoot.define("barCount", val{kind: valFloat, f: float64(hn)}, true)
	for _, bName := range builtinNames {
		childRoot.define(bName, val{kind: valBuiltin, fn: bName}, true)
	}
	if mathObj, ok := scope.get("Math"); ok {
		childRoot.define("Math", mathObj, true)
	}
	// Copy scalar params, strings, and user functions from parent lexical chain without base-TF series.
	var chain []*envScope
	for cur := scope; cur != nil; cur = cur.parent {
		chain = append(chain, cur)
	}
	for idx := len(chain) - 1; idx >= 0; idx-- {
		for k, v := range chain[idx].vars {
			if _, isBuilt := childRoot.vars[k]; isBuilt {
				continue
			}
			if v.kind == valSeriesFloat || v.kind == valSeriesBool {
				continue
			}
			childRoot.define(k, v, chain[idx].consts[k])
		}
	}

	htfVal, err := child.evalExpr(args[1], childRoot)
	m.steps = child.steps
	m.allocBytes = child.allocBytes
	if err != nil {
		return val{}, err
	}

	// Strictly project only COMPLETED HTF bucket (bIdx - 1) onto base bars (zero lookahead).
	if htfVal.kind == valBool || htfVal.kind == valSeriesBool {
		htfB, err := child.toBoolSeries(htfVal)
		if err != nil {
			return val{}, err
		}
		out := make([]bool, m.barCount)
		for i := 0; i < m.barCount; i++ {
			prevBucket := bucketOfBar[i] - 1
			if prevBucket >= 0 && prevBucket < len(htfB) {
				out[i] = htfB[prevBucket]
			}
		}
		return val{kind: valSeriesBool, sb: out}, nil
	}

	htfF, err := child.toFloatSeries(htfVal)
	if err != nil {
		return val{}, err
	}
	out := nanSlice(m.barCount)
	for i := 0; i < m.barCount; i++ {
		prevBucket := bucketOfBar[i] - 1
		if prevBucket >= 0 && prevBucket < len(htfF) {
			out[i] = htfF[prevBucket]
		}
	}
	return val{kind: valSeriesFloat, sf: out}, nil
}

func asScalarBool(v val) bool {
	switch v.kind {
	case valBool:
		return v.b
	case valFloat:
		return isFinite(v.f) && v.f != 0
	case valStr:
		return v.s != ""
	default:
		return false
	}
}

func (m *vm) toBoolSeries(v val) ([]bool, error) {
	switch v.kind {
	case valSeriesBool:
		return v.sb, nil
	case valBool:
		if err := m.chargeAlloc(m.barCount); err != nil {
			return nil, err
		}
		out := make([]bool, m.barCount)
		if v.b {
			for i := range out {
				out[i] = true
			}
		}
		return out, nil
	case valSeriesFloat:
		if err := m.chargeAlloc(m.barCount); err != nil {
			return nil, err
		}
		out := make([]bool, m.barCount)
		for i := 0; i < m.barCount && i < len(v.sf); i++ {
			out[i] = isFinite(v.sf[i]) && v.sf[i] != 0
		}
		return out, nil
	case valFloat:
		if err := m.chargeAlloc(m.barCount); err != nil {
			return nil, err
		}
		out := make([]bool, m.barCount)
		if isFinite(v.f) && v.f != 0 {
			for i := range out {
				out[i] = true
			}
		}
		return out, nil
	default:
		return nil, errors.New("expected boolean or condition series")
	}
}

func (m *vm) toFloatSeries(v val) ([]float64, error) {
	switch v.kind {
	case valSeriesFloat:
		return v.sf, nil
	case valFloat:
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return nil, err
		}
		out := make([]float64, m.barCount)
		for i := range out {
			out[i] = v.f
		}
		return out, nil
	case valBool:
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return nil, err
		}
		out := make([]float64, m.barCount)
		if v.b {
			for i := range out {
				out[i] = 1
			}
		}
		return out, nil
	case valSeriesBool:
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return nil, err
		}
		out := make([]float64, m.barCount)
		for i := 0; i < m.barCount && i < len(v.sb); i++ {
			if v.sb[i] {
				out[i] = 1
			}
		}
		return out, nil
	default:
		return nil, errors.New("expected numeric value or series")
	}
}

func asScalarFloat(v val) (float64, error) {
	switch v.kind {
	case valFloat:
		return v.f, nil
	case valBool:
		if v.b {
			return 1, nil
		}
		return 0, nil
	default:
		return 0, errors.New("expected numeric scalar")
	}
}

func asScalarInt(v val, minVal, maxVal int) (int, error) {
	f, err := asScalarFloat(v)
	if err != nil || !isFinite(f) {
		return 0, errors.New("expected finite integer scalar")
	}
	iv := int(math.Round(f))
	if iv < minVal || iv > maxVal {
		return 0, fmt.Errorf("integer parameter %d out of range [%d, %d]", iv, minVal, maxVal)
	}
	return iv, nil
}

func (m *vm) evalUnary(op tokenKind, rhs val) (val, error) {
	switch op {
	case tokBang:
		if rhs.kind == valSeriesBool || rhs.kind == valSeriesFloat {
			sb, err := m.toBoolSeries(rhs)
			if err != nil {
				return val{}, err
			}
			if err := m.chargeAlloc(len(sb)); err != nil {
				return val{}, err
			}
			out := make([]bool, len(sb))
			for i, b := range sb {
				out[i] = !b
			}
			return val{kind: valSeriesBool, sb: out}, nil
		}
		return val{kind: valBool, b: !asScalarBool(rhs)}, nil

	case tokMinus:
		if rhs.kind == valSeriesFloat {
			if err := m.chargeAlloc(len(rhs.sf) * 8); err != nil {
				return val{}, err
			}
			out := make([]float64, len(rhs.sf))
			for i, f := range rhs.sf {
				out[i] = -f
			}
			return val{kind: valSeriesFloat, sf: out}, nil
		}
		f, err := asScalarFloat(rhs)
		if err != nil {
			return val{}, err
		}
		return val{kind: valFloat, f: -f}, nil

	case tokPlus:
		return rhs, nil
	}
	return val{}, errors.New("unsupported unary operator")
}

func (m *vm) evalBinary(op tokenKind, lhs, rhs val) (val, error) {
	switch op {
	case tokAnd, tokOr:
		isSeries := lhs.kind == valSeriesBool || rhs.kind == valSeriesBool || lhs.kind == valSeriesFloat || rhs.kind == valSeriesFloat
		if !isSeries {
			lb, rb := asScalarBool(lhs), asScalarBool(rhs)
			if op == tokAnd {
				return val{kind: valBool, b: lb && rb}, nil
			}
			return val{kind: valBool, b: lb || rb}, nil
		}
		lsb, err := m.toBoolSeries(lhs)
		if err != nil {
			return val{}, err
		}
		rsb, err := m.toBoolSeries(rhs)
		if err != nil {
			return val{}, err
		}
		if err := m.chargeAlloc(m.barCount); err != nil {
			return val{}, err
		}
		out := make([]bool, m.barCount)
		for i := 0; i < m.barCount; i++ {
			if op == tokAnd {
				out[i] = lsb[i] && rsb[i]
			} else {
				out[i] = lsb[i] || rsb[i]
			}
		}
		return val{kind: valSeriesBool, sb: out}, nil

	case tokLT, tokLE, tokGT, tokGE, tokEQ, tokNE:
		if (op == tokEQ || op == tokNE) && (lhs.kind == valNull || rhs.kind == valNull) {
			same := lhs.kind == valNull && rhs.kind == valNull
			if op == tokNE {
				same = !same
			}
			return val{kind: valBool, b: same}, nil
		}
		if lhs.kind == valStr && rhs.kind == valStr {
			if op == tokEQ {
				return val{kind: valBool, b: lhs.s == rhs.s}, nil
			}
			if op == tokNE {
				return val{kind: valBool, b: lhs.s != rhs.s}, nil
			}
		}
		if lhs.kind == valBool && rhs.kind == valBool && (op == tokEQ || op == tokNE) {
			res := lhs.b == rhs.b
			if op == tokNE {
				res = !res
			}
			return val{kind: valBool, b: res}, nil
		}
		isSeries := lhs.kind == valSeriesFloat || rhs.kind == valSeriesFloat || lhs.kind == valSeriesBool || rhs.kind == valSeriesBool
		if !isSeries {
			lf, err := asScalarFloat(lhs)
			if err != nil {
				return val{}, err
			}
			rf, err := asScalarFloat(rhs)
			if err != nil {
				return val{}, err
			}
			return val{kind: valBool, b: compareScalar(op, lf, rf)}, nil
		}
		lsf, err := m.toFloatSeries(lhs)
		if err != nil {
			return val{}, err
		}
		rsf, err := m.toFloatSeries(rhs)
		if err != nil {
			return val{}, err
		}
		if err := m.chargeAlloc(m.barCount); err != nil {
			return val{}, err
		}
		out := make([]bool, m.barCount)
		for i := 0; i < m.barCount; i++ {
			out[i] = compareScalar(op, lsf[i], rsf[i])
		}
		return val{kind: valSeriesBool, sb: out}, nil

	case tokPlus, tokMinus, tokStar, tokSlash, tokPercent:
		if op == tokPlus && (lhs.kind == valStr || rhs.kind == valStr) {
			ls := fmt.Sprint(scalarPrintable(lhs))
			rs := fmt.Sprint(scalarPrintable(rhs))
			total := len(ls) + len(rs)
			if total > MaxStringBytes {
				return val{}, fmt.Errorf("FasedScript string exceeds %d byte limit", MaxStringBytes)
			}
			m.allocBytes += total
			if m.allocBytes > MaxAllocBytes {
				return val{}, fmt.Errorf("FasedScript memory allocation exceeded %d byte limit", MaxAllocBytes)
			}
			return val{kind: valStr, s: ls + rs}, nil
		}
		isSeries := lhs.kind == valSeriesFloat || rhs.kind == valSeriesFloat || lhs.kind == valSeriesBool || rhs.kind == valSeriesBool
		if !isSeries {
			lf, err := asScalarFloat(lhs)
			if err != nil {
				return val{}, err
			}
			rf, err := asScalarFloat(rhs)
			if err != nil {
				return val{}, err
			}
			return val{kind: valFloat, f: arithScalar(op, lf, rf)}, nil
		}
		lsf, err := m.toFloatSeries(lhs)
		if err != nil {
			return val{}, err
		}
		rsf, err := m.toFloatSeries(rhs)
		if err != nil {
			return val{}, err
		}
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return val{}, err
		}
		out := make([]float64, m.barCount)
		for i := 0; i < m.barCount; i++ {
			out[i] = arithScalar(op, lsf[i], rsf[i])
		}
		return val{kind: valSeriesFloat, sf: out}, nil
	}
	return val{}, errors.New("unsupported binary operator")
}

func (m *vm) evalVecTernary(cond, tVal, fVal val) (val, error) {
	cb, err := m.toBoolSeries(cond)
	if err != nil {
		return val{}, err
	}
	if tVal.kind == valBool || tVal.kind == valSeriesBool {
		tb, err := m.toBoolSeries(tVal)
		if err != nil {
			return val{}, err
		}
		fb, err := m.toBoolSeries(fVal)
		if err != nil {
			return val{}, err
		}
		if err := m.chargeAlloc(m.barCount); err != nil {
			return val{}, err
		}
		out := make([]bool, m.barCount)
		for i := 0; i < m.barCount; i++ {
			if cb[i] {
				out[i] = tb[i]
			} else {
				out[i] = fb[i]
			}
		}
		return val{kind: valSeriesBool, sb: out}, nil
	}
	tf, err := m.toFloatSeries(tVal)
	if err != nil {
		return val{}, err
	}
	ff, err := m.toFloatSeries(fVal)
	if err != nil {
		return val{}, err
	}
	if err := m.chargeAlloc(m.barCount * 8); err != nil {
		return val{}, err
	}
	out := make([]float64, m.barCount)
	for i := 0; i < m.barCount; i++ {
		if cb[i] {
			out[i] = tf[i]
		} else {
			out[i] = ff[i]
		}
	}
	return val{kind: valSeriesFloat, sf: out}, nil
}

func scalarPrintable(v val) string {
	switch v.kind {
	case valStr:
		return v.s
	case valFloat:
		return fmt.Sprintf("%g", v.f)
	case valBool:
		return fmt.Sprintf("%t", v.b)
	default:
		return ""
	}
}

func compareScalar(op tokenKind, a, b float64) bool {
	if !isFinite(a) || !isFinite(b) {
		return false
	}
	switch op {
	case tokLT:
		return a < b
	case tokLE:
		return a <= b
	case tokGT:
		return a > b
	case tokGE:
		return a >= b
	case tokEQ:
		return a == b
	case tokNE:
		return a != b
	default:
		return false
	}
}

func arithScalar(op tokenKind, a, b float64) float64 {
	if !isFinite(a) || !isFinite(b) {
		return math.NaN()
	}
	switch op {
	case tokPlus:
		return a + b
	case tokMinus:
		return a - b
	case tokStar:
		return a * b
	case tokSlash:
		if b == 0 {
			return math.NaN()
		}
		return a / b
	case tokPercent:
		if b == 0 {
			return math.NaN()
		}
		return math.Mod(a, b)
	default:
		return math.NaN()
	}
}

var builtinNames = []string{
	"input", "plot", "signal", "strategy",
	"sma", "ema", "rma", "wma", "dema", "tema", "hma", "vwma",
	"rsi", "atr", "vwap",
	"supertrend", "adx", "stochK", "stochD", "cci", "mfi", "obv", "cmf", "williamsR",
	"keltnerUpper", "keltnerLower", "ichimokuTenkan", "ichimokuKijun",
	"stddev", "stdDev", "bbBasis", "bbUpper", "bbLower",
	"macdLine", "macdSignal", "macdHist",
	"highest", "lowest", "roc", "shift", "zscore", "zScore",
	"pivothigh", "pivotHigh", "pivotlow", "pivotLow",
	"htf", "cum", "barsSince", "valueWhen",
	"volumeRatio", "volume_ratio",
	"crossover", "crossOver", "crossunder", "crossUnder",
	"rising", "falling", "nz",
	"abs", "min", "max", "clamp", "sqrt", "log", "pow", "round", "floor", "ceil",
}

func isFullSeriesRollingBuiltin(name string) bool {
	switch name {
	case "sma", "ema", "rma", "wma", "dema", "tema", "hma", "vwma",
		"rsi", "atr", "vwap",
		"supertrend", "adx", "stochK", "stochD", "cci", "mfi", "obv", "cmf", "williamsR",
		"keltnerUpper", "keltnerLower", "ichimokuTenkan", "ichimokuKijun",
		"stddev", "stdDev", "bbBasis", "bbUpper", "bbLower",
		"macdLine", "macdSignal", "macdHist",
		"highest", "lowest", "roc", "shift", "zscore", "zScore",
		"pivothigh", "pivotHigh", "pivotlow", "pivotLow",
		"htf", "cum", "barsSince", "valueWhen",
		"volumeRatio", "volume_ratio",
		"crossover", "crossOver", "crossunder", "crossUnder",
		"rising", "falling":
		return true
	default:
		return false
	}
}

func (m *vm) chargeRollingSteps(period int) error {
	extraCost := (m.barCount * maxIntVal(1, period)) / 8
	if extraCost < 1 {
		extraCost = 1
	}
	return m.step(extraCost)
}

func (m *vm) callBuiltin(name string, args []val) (val, error) {
	if m.barIndex >= 0 && isFullSeriesRollingBuiltin(name) {
		return val{}, fmt.Errorf("full-series indicator %q cannot be called inside per-bar var recurrence (precompute outside var recurrence)", name)
	}
	if err := m.step(maxIntVal(1, m.barCount/64)); err != nil {
		return val{}, err
	}
	switch name {
	case "input":
		if len(args) < 2 || args[0].kind != valStr || strings.TrimSpace(args[0].s) == "" {
			return val{}, errors.New("input(name, default, [min, max, step]) requires name string and numeric default")
		}
		paramName := strings.TrimSpace(args[0].s)
		def, err := asScalarFloat(args[1])
		if err != nil || !isFinite(def) {
			return val{}, errors.New("input default must be finite number")
		}
		spec := InputSpec{Name: paramName, Default: def, Min: def, Max: def, Step: 1}
		if len(args) >= 3 {
			if v, err := asScalarFloat(args[2]); err == nil && isFinite(v) {
				spec.Min = v
			}
		}
		if len(args) >= 4 {
			if v, err := asScalarFloat(args[3]); err == nil && isFinite(v) {
				spec.Max = v
			}
		}
		if len(args) >= 5 {
			if v, err := asScalarFloat(args[4]); err == nil && isFinite(v) && v > 0 {
				spec.Step = v
			}
		}
		if spec.Max < spec.Min {
			spec.Max = spec.Min
		}
		if !m.seenIn[paramName] && len(m.inputs) < MaxInputs {
			m.seenIn[paramName] = true
			m.inputs = append(m.inputs, spec)
		}
		chosen := def
		if override, ok := m.params[paramName]; ok && isFinite(override) {
			chosen = override
			if spec.Max > spec.Min {
				if chosen < spec.Min {
					chosen = spec.Min
				} else if chosen > spec.Max {
					chosen = spec.Max
				}
			}
		}
		m.resolved[paramName] = chosen
		return val{kind: valFloat, f: chosen}, nil

	case "plot":
		if len(args) < 2 || args[0].kind != valStr {
			return val{}, errors.New("plot(name, series, [tone, pane]) requires name and series")
		}
		if len(m.plots) >= MaxPlots {
			return val{kind: valNull}, nil
		}
		sf, err := m.toFloatSeries(args[1])
		if err != nil {
			return val{}, err
		}
		tone := "accent"
		if len(args) >= 3 && args[2].kind == valStr && args[2].s != "" {
			tone = strings.ToLower(strings.TrimSpace(args[2].s))
		}
		pane := "overlay"
		if len(args) >= 4 && args[3].kind == valStr && args[3].s != "" {
			pane = strings.ToLower(strings.TrimSpace(args[3].s))
		}
		vals := make([]NullableFloat, m.barCount)
		for i := 0; i < m.barCount; i++ {
			vals[i] = NullableFloat(sf[i])
		}
		m.plots = append(m.plots, PlotSeries{
			Name:   args[0].s,
			Tone:   tone,
			Pane:   pane,
			Values: vals,
		})
		return val{kind: valNull}, nil

	case "signal":
		if len(args) < 2 || args[0].kind != valStr {
			return val{}, errors.New("signal(kind, cond) requires string kind and boolean condition")
		}
		sb, err := m.toBoolSeries(args[1])
		if err != nil {
			return val{}, err
		}
		if len(m.signals) < MaxPlots {
			m.signals = append(m.signals, SignalMarker{
				Kind: strings.ToLower(strings.TrimSpace(args[0].s)),
				Bars: sb,
			})
		}
		return val{kind: valNull}, nil

	case "strategy":
		if len(args) < 1 || args[0].kind != valObject {
			return val{}, errors.New("strategy({...}) requires configuration object")
		}
		obj := args[0].obj
		if v, ok := obj["long"]; ok && v.kind != valNull {
			b, err := m.toBoolSeries(v)
			if err != nil {
				return val{}, fmt.Errorf("strategy.long: %w", err)
			}
			m.strategy.Long = b
		}
		if v, ok := obj["exitLong"]; ok && v.kind != valNull {
			b, err := m.toBoolSeries(v)
			if err != nil {
				return val{}, fmt.Errorf("strategy.exitLong: %w", err)
			}
			m.strategy.ExitLong = b
		}
		if v, ok := obj["short"]; ok && v.kind != valNull {
			b, err := m.toBoolSeries(v)
			if err != nil {
				return val{}, fmt.Errorf("strategy.short: %w", err)
			}
			m.strategy.Short = b
		}
		if v, ok := obj["exitShort"]; ok && v.kind != valNull {
			b, err := m.toBoolSeries(v)
			if err != nil {
				return val{}, fmt.Errorf("strategy.exitShort: %w", err)
			}
			m.strategy.ExitShort = b
		}
		if v, ok := obj["stopLossPct"]; ok {
			if f, err := asScalarFloat(v); err == nil && isFinite(f) && f >= 0 && f <= 95 {
				m.strategy.StopLossPct = f
			}
		}
		if v, ok := obj["takeProfitPct"]; ok {
			if f, err := asScalarFloat(v); err == nil && isFinite(f) && f >= 0 && f <= 1000 {
				m.strategy.TakeProfitPct = f
			}
		}
		if v, ok := obj["trailingAtrMult"]; ok {
			if f, err := asScalarFloat(v); err == nil && isFinite(f) && f >= 0 && f <= 20 {
				m.strategy.TrailingAtrMult = f
			}
		}
		if v, ok := obj["sizePct"]; ok {
			if f, err := asScalarFloat(v); err == nil && isFinite(f) && f > 0 && f <= 100 {
				m.strategy.SizePct = f
			}
		}
		if v, ok := obj["leverage"]; ok {
			if f, err := asScalarFloat(v); err == nil && isFinite(f) && f >= 1 && f <= 50 {
				m.strategy.Leverage = f
			}
		}
		if v, ok := obj["pyramiding"]; ok {
			if p, err := asScalarInt(v, 1, 10); err == nil {
				m.strategy.Pyramiding = p
			}
		}
		if v, ok := obj["partialTPs"]; ok && v.kind == valArray {
			var partials []PartialTPSpec
			totalPct := 0.0
			for _, item := range v.arr {
				if item.kind != valObject || len(partials) >= 4 {
					continue
				}
				pctVal, okP := item.obj["pct"]
				qtyVal, okQ := item.obj["qtyPct"]
				if !okP || !okQ {
					continue
				}
				pctF, errP := asScalarFloat(pctVal)
				qtyF, errQ := asScalarFloat(qtyVal)
				if errP != nil || errQ != nil || !isFinite(pctF) || !isFinite(qtyF) || pctF <= 0 || qtyF <= 0 || qtyF > 100 {
					continue
				}
				if totalPct+qtyF > 100.0 {
					qtyF = 100.0 - totalPct
				}
				if qtyF <= 0 {
					continue
				}
				totalPct += qtyF
				partials = append(partials, PartialTPSpec{Pct: pctF, QtyPct: qtyF})
			}
			if len(partials) > 1 {
				for i := 0; i < len(partials); i++ {
					for j := i + 1; j < len(partials); j++ {
						if partials[j].Pct < partials[i].Pct {
							partials[i], partials[j] = partials[j], partials[i]
						}
					}
				}
			}
			m.strategy.PartialTPs = partials
		}
		return val{kind: valNull}, nil

	case "sma", "ema", "rma", "wma", "dema", "tema", "hma", "vwma", "rsi", "stddev", "stdDev", "bbBasis", "highest", "lowest", "roc", "zscore", "zScore":
		if len(args) < 2 {
			return val{}, fmt.Errorf("%s(src, period) requires 2 arguments", name)
		}
		src, err := m.toFloatSeries(args[0])
		if err != nil {
			return val{}, err
		}
		period, err := asScalarInt(args[1], 1, 500)
		if err != nil {
			return val{}, err
		}
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return val{}, err
		}
		switch name {
		case "wma", "hma", "vwma", "highest", "lowest", "stddev", "stdDev", "zscore", "zScore":
			extraCost := (m.barCount * period) / 64
			if extraCost < 1 {
				extraCost = 1
			}
			if err := m.step(extraCost); err != nil {
				return val{}, err
			}
		}
		var res []float64
		switch name {
		case "sma", "bbBasis":
			res = SMA(src, period)
		case "ema":
			res = EMA(src, period)
		case "rma":
			res = RMA(src, period)
		case "wma":
			res = WMA(src, period)
		case "dema":
			res = DEMA(src, period)
		case "tema":
			res = TEMA(src, period)
		case "hma":
			res = HMA(src, period)
		case "vwma":
			res = VWMA(src, m.candles, period)
		case "rsi":
			res = RSI(src, period)
		case "stddev", "stdDev":
			res = StdDev(src, period)
		case "highest":
			res = Highest(src, period)
		case "lowest":
			res = Lowest(src, period)
		case "roc":
			res = ROC(src, period)
		case "zscore", "zScore":
			res = ZScore(src, period)
		}
		return val{kind: valSeriesFloat, sf: res}, nil

	case "supertrend":
		period := 10
		mult := 3.0
		if len(args) >= 1 {
			p, err := asScalarInt(args[0], 1, 500)
			if err != nil {
				return val{}, err
			}
			period = p
		}
		if len(args) >= 2 {
			mv, err := asScalarFloat(args[1])
			if err != nil || !isFinite(mv) || mv <= 0 {
				return val{}, errors.New("supertrend multiplier must be positive")
			}
			mult = mv
		}
		if err := m.chargeAlloc(m.barCount * 16); err != nil {
			return val{}, err
		}
		return val{kind: valSeriesFloat, sf: Supertrend(m.candles, period, mult)}, nil

	case "adx", "stochK", "cci", "mfi", "cmf", "williamsR", "ichimokuTenkan", "ichimokuKijun":
		defaultPeriod := 14
		switch name {
		case "cci", "cmf":
			defaultPeriod = 20
		case "ichimokuTenkan":
			defaultPeriod = 9
		case "ichimokuKijun":
			defaultPeriod = 26
		}
		period := defaultPeriod
		if len(args) >= 1 {
			p, err := asScalarInt(args[0], 1, 500)
			if err != nil {
				return val{}, err
			}
			period = p
		}
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return val{}, err
		}
		if name != "adx" {
			if err := m.chargeRollingSteps(period); err != nil {
				return val{}, err
			}
		}
		var res []float64
		switch name {
		case "adx":
			res = ADX(m.candles, period)
		case "stochK":
			res = StochK(m.candles, period)
		case "cci":
			res = CCI(m.candles, period)
		case "mfi":
			res = MFI(m.candles, period)
		case "cmf":
			res = CMF(m.candles, period)
		case "williamsR":
			res = WilliamsR(m.candles, period)
		case "ichimokuTenkan", "ichimokuKijun":
			res = IchimokuMid(m.candles, period)
		}
		return val{kind: valSeriesFloat, sf: res}, nil

	case "stochD":
		kPeriod, dPeriod := 14, 3
		if len(args) >= 1 {
			p, err := asScalarInt(args[0], 1, 500)
			if err != nil {
				return val{}, err
			}
			kPeriod = p
		}
		if len(args) >= 2 {
			p, err := asScalarInt(args[1], 1, 200)
			if err != nil {
				return val{}, err
			}
			dPeriod = p
		}
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return val{}, err
		}
		if err := m.chargeRollingSteps(kPeriod + dPeriod); err != nil {
			return val{}, err
		}
		return val{kind: valSeriesFloat, sf: StochD(m.candles, kPeriod, dPeriod)}, nil

	case "obv":
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return val{}, err
		}
		return val{kind: valSeriesFloat, sf: OBV(m.candles)}, nil

	case "keltnerUpper", "keltnerLower":
		period := 20
		mult := 2.0
		if len(args) >= 1 {
			p, err := asScalarInt(args[0], 1, 500)
			if err != nil {
				return val{}, err
			}
			period = p
		}
		if len(args) >= 2 {
			mv, err := asScalarFloat(args[1])
			if err != nil || !isFinite(mv) || mv <= 0 {
				return val{}, errors.New("keltner multiplier must be positive")
			}
			mult = mv
		}
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return val{}, err
		}
		return val{kind: valSeriesFloat, sf: KeltnerBand(m.candles, period, mult, name == "keltnerUpper")}, nil

	case "atr":
		period := 14
		if len(args) >= 1 {
			p, err := asScalarInt(args[0], 1, 500)
			if err != nil {
				return val{}, err
			}
			period = p
		}
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return val{}, err
		}
		return val{kind: valSeriesFloat, sf: ATR(m.candles, period)}, nil

	case "vwap":
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return val{}, err
		}
		return val{kind: valSeriesFloat, sf: VWAP(m.candles)}, nil

	case "bbUpper", "bbLower":
		if len(args) < 2 {
			return val{}, fmt.Errorf("%s(src, period, [mult]) requires at least 2 arguments", name)
		}
		src, err := m.toFloatSeries(args[0])
		if err != nil {
			return val{}, err
		}
		period, err := asScalarInt(args[1], 1, 500)
		if err != nil {
			return val{}, err
		}
		mult := 2.0
		if len(args) >= 3 {
			mv, err := asScalarFloat(args[2])
			if err != nil || !isFinite(mv) || mv <= 0 {
				return val{}, errors.New("bollinger multiplier must be positive")
			}
			mult = mv
		}
		if err := m.chargeAlloc(m.barCount * 16); err != nil {
			return val{}, err
		}
		if err := m.chargeRollingSteps(period); err != nil {
			return val{}, err
		}
		if name == "bbUpper" {
			return val{kind: valSeriesFloat, sf: BBUpper(src, period, mult)}, nil
		}
		return val{kind: valSeriesFloat, sf: BBLower(src, period, mult)}, nil

	case "macdLine", "macdSignal", "macdHist":
		if len(args) < 1 {
			return val{}, fmt.Errorf("%s(src, [fast, slow, signal]) requires source series", name)
		}
		src, err := m.toFloatSeries(args[0])
		if err != nil {
			return val{}, err
		}
		fast, slow, sig := 12, 26, 9
		if len(args) >= 2 {
			if fast, err = asScalarInt(args[1], 1, 200); err != nil {
				return val{}, err
			}
		}
		if len(args) >= 3 {
			if slow, err = asScalarInt(args[2], 2, 500); err != nil {
				return val{}, err
			}
		}
		if len(args) >= 4 {
			if sig, err = asScalarInt(args[3], 1, 200); err != nil {
				return val{}, err
			}
		}
		if err := m.chargeAlloc(m.barCount * 24); err != nil {
			return val{}, err
		}
		l, s, h := MACD(src, fast, slow, sig)
		switch name {
		case "macdLine":
			return val{kind: valSeriesFloat, sf: l}, nil
		case "macdSignal":
			return val{kind: valSeriesFloat, sf: s}, nil
		default:
			return val{kind: valSeriesFloat, sf: h}, nil
		}

	case "shift":
		if len(args) < 2 {
			return val{}, errors.New("shift(src, lag) requires 2 arguments")
		}
		src, err := m.toFloatSeries(args[0])
		if err != nil {
			return val{}, err
		}
		lagF, err := asScalarFloat(args[1])
		if err != nil || !isFinite(lagF) {
			return val{}, errors.New("shift lag must be finite integer")
		}
		lag := int(math.Round(lagF))
		if lag > 5000 {
			return val{}, errors.New("shift lag exceeds maximum 5000 bars")
		}
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return val{}, err
		}
		out, err := Shift(src, lag)
		if err != nil {
			return val{}, err
		}
		return val{kind: valSeriesFloat, sf: out}, nil

	case "volumeRatio", "volume_ratio":
		period := 20
		if len(args) >= 1 {
			p, err := asScalarInt(args[0], 1, 500)
			if err != nil {
				return val{}, err
			}
			period = p
		}
		if err := m.chargeAlloc(m.barCount * 24); err != nil {
			return val{}, err
		}
		volS := make([]float64, m.barCount)
		for i, c := range m.candles {
			volS[i] = c.Volume
		}
		mean := SMA(volS, period)
		out := nanSlice(m.barCount)
		for i := 0; i < m.barCount; i++ {
			if isFinite(volS[i]) && isFinite(mean[i]) && mean[i] > 0 {
				out[i] = volS[i] / mean[i]
			}
		}
		return val{kind: valSeriesFloat, sf: out}, nil

	case "crossover", "crossOver":
		if len(args) < 2 {
			return val{}, errors.New("crossover(a, b) requires 2 arguments")
		}
		a, err := m.toFloatSeries(args[0])
		if err != nil {
			return val{}, err
		}
		b, err := m.toFloatSeries(args[1])
		if err != nil {
			return val{}, err
		}
		if err := m.chargeAlloc(m.barCount); err != nil {
			return val{}, err
		}
		return val{kind: valSeriesBool, sb: Crossover(a, b)}, nil

	case "crossunder", "crossUnder":
		if len(args) < 2 {
			return val{}, errors.New("crossunder(a, b) requires 2 arguments")
		}
		a, err := m.toFloatSeries(args[0])
		if err != nil {
			return val{}, err
		}
		b, err := m.toFloatSeries(args[1])
		if err != nil {
			return val{}, err
		}
		if err := m.chargeAlloc(m.barCount); err != nil {
			return val{}, err
		}
		return val{kind: valSeriesBool, sb: Crossunder(a, b)}, nil

	case "rising", "falling":
		if len(args) < 1 {
			return val{}, fmt.Errorf("%s(src, [bars]) requires source series", name)
		}
		src, err := m.toFloatSeries(args[0])
		if err != nil {
			return val{}, err
		}
		lookback := 1
		if len(args) >= 2 {
			if lookback, err = asScalarInt(args[1], 1, 50); err != nil {
				return val{}, err
			}
		}
		if err := m.chargeAlloc(m.barCount); err != nil {
			return val{}, err
		}
		if name == "rising" {
			return val{kind: valSeriesBool, sb: Rising(src, lookback)}, nil
		}
		return val{kind: valSeriesBool, sb: Falling(src, lookback)}, nil

	case "pivothigh", "pivotHigh", "pivotlow", "pivotLow":
		var src []float64
		var leftVal, rightVal val
		if len(args) == 2 {
			leftVal, rightVal = args[0], args[1]
			if err := m.chargeAlloc(m.barCount * 8); err != nil {
				return val{}, err
			}
			src = make([]float64, m.barCount)
			for i, c := range m.candles {
				if name == "pivothigh" || name == "pivotHigh" {
					src[i] = c.High
				} else {
					src[i] = c.Low
				}
			}
		} else if len(args) >= 3 {
			var err error
			src, err = m.toFloatSeries(args[0])
			if err != nil {
				return val{}, err
			}
			leftVal, rightVal = args[1], args[2]
		} else {
			return val{}, fmt.Errorf("%s([src], leftBars, rightBars) requires 2 or 3 arguments", name)
		}
		leftBars, err := asScalarInt(leftVal, 1, 100)
		if err != nil {
			return val{}, err
		}
		rightBars, err := asScalarInt(rightVal, 1, 100)
		if err != nil {
			return val{}, err
		}
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return val{}, err
		}
		if err := m.chargeRollingSteps(leftBars + rightBars); err != nil {
			return val{}, err
		}
		if name == "pivothigh" || name == "pivotHigh" {
			return val{kind: valSeriesFloat, sf: PivotHigh(src, leftBars, rightBars)}, nil
		}
		return val{kind: valSeriesFloat, sf: PivotLow(src, leftBars, rightBars)}, nil

	case "cum":
		if len(args) < 1 {
			return val{}, errors.New("cum(src) requires 1 argument")
		}
		src, err := m.toFloatSeries(args[0])
		if err != nil {
			return val{}, err
		}
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return val{}, err
		}
		return val{kind: valSeriesFloat, sf: CumSum(src)}, nil

	case "barsSince":
		if len(args) < 1 {
			return val{}, errors.New("barsSince(cond) requires 1 argument")
		}
		cond, err := m.toBoolSeries(args[0])
		if err != nil {
			return val{}, err
		}
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return val{}, err
		}
		return val{kind: valSeriesFloat, sf: BarsSince(cond)}, nil

	case "valueWhen":
		if len(args) < 2 {
			return val{}, errors.New("valueWhen(cond, src, [occurrence]) requires 2 or 3 arguments")
		}
		cond, err := m.toBoolSeries(args[0])
		if err != nil {
			return val{}, err
		}
		src, err := m.toFloatSeries(args[1])
		if err != nil {
			return val{}, err
		}
		occ := 0
		if len(args) >= 3 {
			occ, err = asScalarInt(args[2], 0, 63)
			if err != nil {
				return val{}, err
			}
		}
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return val{}, err
		}
		return val{kind: valSeriesFloat, sf: ValueWhen(cond, src, occ)}, nil

	case "nz":
		if len(args) < 1 {
			return val{}, errors.New("nz(src, [fallback]) requires source")
		}
		arg0 := args[0]
		if m.barIndex >= 0 {
			arg0 = m.atBar(arg0, m.barIndex)
		}
		fallback := 0.0
		if len(args) >= 2 {
			fbVal := args[1]
			if m.barIndex >= 0 {
				fbVal = m.atBar(fbVal, m.barIndex)
			}
			fb, err := asScalarFloat(fbVal)
			if err != nil || !isFinite(fb) {
				return val{}, errors.New("nz fallback must be finite")
			}
			fallback = fb
		}
		if arg0.kind == valFloat || m.barIndex >= 0 {
			f, err := asScalarFloat(arg0)
			if err == nil && isFinite(f) {
				return val{kind: valFloat, f: f}, nil
			}
			return val{kind: valFloat, f: fallback}, nil
		}
		src, err := m.toFloatSeries(arg0)
		if err != nil {
			return val{}, err
		}
		if err := m.chargeAlloc(len(src) * 8); err != nil {
			return val{}, err
		}
		return val{kind: valSeriesFloat, sf: NZ(src, fallback)}, nil

	case "abs", "sqrt", "log", "round", "floor", "ceil":
		if len(args) < 1 {
			return val{}, fmt.Errorf("%s(x) requires 1 argument", name)
		}
		fn := mapScalarMath(name)
		arg0 := args[0]
		if m.barIndex >= 0 {
			arg0 = m.atBar(arg0, m.barIndex)
		}
		if arg0.kind != valSeriesFloat {
			f, err := asScalarFloat(arg0)
			if err != nil {
				return val{}, err
			}
			return val{kind: valFloat, f: fn(f)}, nil
		}
		if err := m.chargeAlloc(len(arg0.sf) * 8); err != nil {
			return val{}, err
		}
		out := make([]float64, len(arg0.sf))
		for i, v := range arg0.sf {
			out[i] = fn(v)
		}
		return val{kind: valSeriesFloat, sf: out}, nil

	case "min", "max", "pow":
		if len(args) < 2 {
			return val{}, fmt.Errorf("%s(a, b) requires 2 arguments", name)
		}
		a0, a1 := args[0], args[1]
		if m.barIndex >= 0 {
			a0 = m.atBar(a0, m.barIndex)
			a1 = m.atBar(a1, m.barIndex)
		}
		if a0.kind != valSeriesFloat && a1.kind != valSeriesFloat {
			a, err := asScalarFloat(a0)
			if err != nil {
				return val{}, err
			}
			b, err := asScalarFloat(a1)
			if err != nil {
				return val{}, err
			}
			return val{kind: valFloat, f: pairScalarMath(name, a, b)}, nil
		}
		as, err := m.toFloatSeries(a0)
		if err != nil {
			return val{}, err
		}
		bs, err := m.toFloatSeries(a1)
		if err != nil {
			return val{}, err
		}
		if err := m.chargeAlloc(m.barCount * 8); err != nil {
			return val{}, err
		}
		out := make([]float64, m.barCount)
		for i := 0; i < m.barCount; i++ {
			out[i] = pairScalarMath(name, as[i], bs[i])
		}
		return val{kind: valSeriesFloat, sf: out}, nil

	case "clamp":
		if len(args) < 3 {
			return val{}, errors.New("clamp(x, lo, hi) requires 3 arguments")
		}
		arg0, arg1, arg2 := args[0], args[1], args[2]
		if m.barIndex >= 0 {
			arg0 = m.atBar(arg0, m.barIndex)
			arg1 = m.atBar(arg1, m.barIndex)
			arg2 = m.atBar(arg2, m.barIndex)
		}
		lo, err := asScalarFloat(arg1)
		if err != nil {
			return val{}, err
		}
		hi, err := asScalarFloat(arg2)
		if err != nil {
			return val{}, err
		}
		if arg0.kind != valSeriesFloat {
			x, err := asScalarFloat(arg0)
			if err != nil {
				return val{}, err
			}
			return val{kind: valFloat, f: math.Min(hi, math.Max(lo, x))}, nil
		}
		if err := m.chargeAlloc(len(arg0.sf) * 8); err != nil {
			return val{}, err
		}
		out := make([]float64, len(arg0.sf))
		for i, x := range arg0.sf {
			if !isFinite(x) {
				out[i] = math.NaN()
			} else {
				out[i] = math.Min(hi, math.Max(lo, x))
			}
		}
		return val{kind: valSeriesFloat, sf: out}, nil
	}

	return val{}, fmt.Errorf("unknown builtin %q", name)
}

func mapScalarMath(name string) func(float64) float64 {
	return func(x float64) float64 {
		if !isFinite(x) {
			return math.NaN()
		}
		switch name {
		case "abs":
			return math.Abs(x)
		case "sqrt":
			if x < 0 {
				return math.NaN()
			}
			return math.Sqrt(x)
		case "log":
			if x <= 0 {
				return math.NaN()
			}
			return math.Log(x)
		case "round":
			return math.Round(x)
		case "floor":
			return math.Floor(x)
		case "ceil":
			return math.Ceil(x)
		default:
			return x
		}
	}
}

func pairScalarMath(name string, a, b float64) float64 {
	if !isFinite(a) || !isFinite(b) {
		return math.NaN()
	}
	switch name {
	case "min":
		return math.Min(a, b)
	case "max":
		return math.Max(a, b)
	case "pow":
		return math.Pow(a, b)
	default:
		return math.NaN()
	}
}

func maxIntVal(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// EvaluateSource shares the cached compiler and caller-bounded evaluation across automated consumers.
func EvaluateSource(ctx context.Context, id, source string, bars []marketdata.Candle) (EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return EvalResult{}, err
	}
	prog, err := CompileCached(id, source)
	if err != nil {
		return EvalResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, DefaultEvalTimeout)
	defer cancel()
	return prog.EvalContext(ctx, bars, nil)
}
