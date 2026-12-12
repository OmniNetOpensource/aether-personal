// 本文件实现常驻工具 run_code：在 Go 进程内嵌无文件/网络权限的 Goja JavaScript 解释器，
// 让模型通过现代 JS 短脚本显式编排工具的串行、有界并发、循环、正则与条件过滤，并通过侧信道透传多模态图片与聊天可见气泡。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/dop251/goja"
	"github.com/google/uuid"
)

const (
	// RunCodeName 是模型用来编写 JavaScript 脚本编排多步工具调用的常驻工具名。
	RunCodeName = "run_code"

	codeModeTimeout          = 4 * time.Minute
	codeModeCPUBudget        = 5 * time.Second
	codeModeMaxCallStackSize = 512
	codeModeMaxToolCalls     = 30
	codeModeMaxParallelSize  = 16
	codeModeMaxConcurrency   = 8
	codeModeMaxPrintBytes    = 1 << 20
)

var (
	errCodeModeCPULimit   = errors.New("JavaScript CPU time limit (5s) exceeded")
	errCodeModePrintLimit = errors.New("print output exceeded the 1 MiB limit")
	errCodeModeTimeout    = errors.New("run_code timed out after 4 minutes")
	gojaPromiseType       = reflect.TypeOf((*goja.Promise)(nil))
)

// CodeModeToolRunner 由 agent 请求后阶段注入，按目标工具的事务属性执行单次子调用；
// 普通工具失败应格式化为 "Error: ..." 作为 output 返回，仅租约丢失或上下文取消等致命错误通过 err 向上抛出。
type CodeModeToolRunner func(ctx context.Context, tool Tool, arguments string) (output string, err error)

// runCodeTool 声明常驻的脚本编排入口；真正执行由 agent 请求后阶段调用 ExecuteCodeMode 以接管子事务租约校验。
var runCodeTool = Tool{
	Name: RunCodeName,
	Definition: functionDefinition(
		RunCodeName,
		"Run a short JavaScript (ES6+) script in an isolated in-process sandbox to orchestrate multiple tool calls with explicit ordering, bounded parallelism, loops, regex, try/catch, and filtering before returning concise results. Builtins available inside the script: call(name, arguments={}) runs one tool and returns a string synchronously; parallel(calls) runs up to 16 calls concurrently (max 8 in flight), where each item is [name, arguments] or {name, arguments}, and returns a string array in input order; print(...args) and console.log(...args) append output returned to you (or the final expression / top-level return value is returned if nothing was printed). Top-level await and async/await are supported (await on call()/parallel() works though optional; use parallel() rather than Promise.all() for true concurrency). Standard JS globals (JSON, RegExp, Date, Math, Array, Map, Set, Promise, template literals, optional chaining ?., nullish coalescing ??) are available; there is no require, fs, fetch, setTimeout, or external event loop. Any tool available directly or via call_tool (including sandbox_* and deferred tools) can be called by exact name (never call run_code or call_tool recursively). Images from read_image/screenshot and chat cards from sandbox_send_file are forwarded automatically. Prefer run_code when combining dependent steps, loops, conditional branches, or structured filtering (extracting JSON fields, regex matches, or target sections); avoid blindly head-slicing raw webpages with .slice(0, N)—print the full text instead so large outputs spill automatically to output_id for read_tool_output. Use normal direct calls for a single tool or step-by-step GUI exploration.",
		toolParams{
			Properties: map[string]toolParam{
				"code": {
					Type:        "string",
					Description: "JavaScript script using call(), parallel(), and print()/console.log() (top-level await and return are supported).",
				},
			},
			Required: []string{"code"},
		},
	),
	OutsideTransaction: true,
	ContentArray:       true,
	UserVisibleParts:   true,
	Execute: func(_ context.Context, _ Dependencies, _ *database.Queries, _ uuid.UUID, _ string) (string, error) {
		return "Error: run_code must be dispatched through the agent runner", nil
	},
}

// codeModeCallRecord 记录脚本内每一次子工具调用的结果状态，用于异常或无输出时向模型回报已发生的副作用轨迹。
type codeModeCallRecord struct {
	name   string
	failed bool
}

// codeModeSideChannel 收集单次子工具返回的非文本多模态块（如 image_url）与用户可见聊天气泡 parts。
type codeModeSideChannel struct {
	images []json.RawMessage
	parts  []json.RawMessage
}

// cpuWatchdog 统计脚本累计消耗的纯 JS 计算时长：进入外部工具等待 I/O 时暂停计时，返回 JS 前恢复，超时即中断 VM 防死循环。
type cpuWatchdog struct {
	mu        sync.Mutex
	remaining time.Duration
	startedAt time.Time
	running   bool
	stopped   bool
	timer     *time.Timer
	onExpire  func()
}

// newCPUWatchdog 构造一个带固定累计计算预算的可暂停看门狗。
func newCPUWatchdog(budget time.Duration, onExpire func()) *cpuWatchdog {
	return &cpuWatchdog{remaining: budget, onExpire: onExpire}
}

// resume 恢复纯 JS 计算计时；若预算已耗尽则立即触发中断回调。
func (w *cpuWatchdog) resume() {
	w.mu.Lock()
	if w.stopped || w.running {
		w.mu.Unlock()
		return
	}
	if w.remaining <= 0 {
		w.stopped = true
		onExpire := w.onExpire
		w.mu.Unlock()
		onExpire()
		return
	}
	w.running = true
	w.startedAt = time.Now()
	w.timer = time.AfterFunc(w.remaining, w.fire)
	w.mu.Unlock()
}

// pause 在进入外部工具 I/O 前暂停计时并扣减本段已消耗的纯 JS 时间。
func (w *cpuWatchdog) pause() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped || !w.running {
		return
	}
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	w.remaining -= time.Since(w.startedAt)
	w.running = false
}

// fire 在纯 JS 计算预算耗尽时触发中断；通过 running 标记保证不会在外部工具 I/O 期间误触发。
func (w *cpuWatchdog) fire() {
	w.mu.Lock()
	if w.stopped || !w.running {
		w.mu.Unlock()
		return
	}
	w.stopped = true
	w.running = false
	w.remaining = 0
	w.timer = nil
	onExpire := w.onExpire
	w.mu.Unlock()
	onExpire()
}

// stop 永久停止看门狗并释放底层定时器。
func (w *cpuWatchdog) stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopped = true
	w.running = false
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
}

// codeModeState 保存单次 run_code 执行期间的 VM 引用、看门狗、输出缓冲、侧信道与致命取消状态。
type codeModeState struct {
	runCtx    context.Context
	cancelRun context.CancelFunc
	runner    CodeModeToolRunner
	vm        *goja.Runtime
	watchdog  *cpuWatchdog

	mu          sync.Mutex
	toolCalls   int
	trace       []codeModeCallRecord
	images      []json.RawMessage
	parts       []json.RawMessage
	printBuf    strings.Builder
	printExceed bool
	cpuExceed   bool
	fatalErr    error
}

// ExecuteCodeMode 解析参数并在受限 Goja JavaScript 沙箱内执行模型提交的脚本，返回可供 prepareToolResultMessage 封装的回执。
func ExecuteCodeMode(parentCtx context.Context, rawArguments string, runner CodeModeToolRunner) (string, error) {
	var parsed struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal([]byte(rawArguments), &parsed); err != nil {
		return "Error: run_code arguments must be JSON with a code string", nil
	}
	if strings.TrimSpace(parsed.Code) == "" {
		return "Error: code must not be empty", nil
	}

	runCtx, cancelRun := context.WithTimeout(parentCtx, codeModeTimeout)
	defer cancelRun()

	vm := goja.New()
	vm.SetMaxCallStackSize(codeModeMaxCallStackSize)

	state := &codeModeState{
		runCtx:    runCtx,
		cancelRun: cancelRun,
		runner:    runner,
		vm:        vm,
	}
	state.watchdog = newCPUWatchdog(codeModeCPUBudget, func() {
		state.mu.Lock()
		state.cpuExceed = true
		state.mu.Unlock()
		vm.Interrupt(errCodeModeCPULimit)
	})
	defer state.watchdog.stop()

	// 父上下文取消或 4 分钟脚本总超时立即通过 vm.Interrupt 穿透 JS try/catch 中止执行。
	stopCancel := context.AfterFunc(runCtx, func() {
		if parentCtx.Err() != nil {
			vm.Interrupt(context.Cause(parentCtx))
			return
		}
		vm.Interrupt(errCodeModeTimeout)
	})
	defer stopCancel()

	if err := state.bindBuiltins(); err != nil {
		return "", fmt.Errorf("bind run_code builtins: %w", err)
	}

	// 先按普通 Script 编译以保留末行表达式返回值与原始行号；若含顶层 await/return 导致语法报错，再包成 async IIFE 编译。
	program, execErr := goja.Compile("run_code.js", parsed.Code, false)
	if execErr != nil {
		if asyncProgram, asyncErr := goja.Compile("run_code.js", "(async () => {\n"+parsed.Code+"\n})()", false); asyncErr == nil {
			program = asyncProgram
			execErr = nil
		}
	}

	var resultVal goja.Value
	if execErr == nil {
		state.watchdog.resume()
		resultVal, execErr = vm.RunProgram(program)
		state.watchdog.stop()
	}

	// 租约丢失或父上下文被用户新输入/关机取消属于控制流中止，向上返回让 Runner 处理，不写半截回执。
	if fatal := state.getFatalErr(); fatal != nil {
		return "", fatal
	}
	if parentCtx.Err() != nil {
		return "", context.Cause(parentCtx)
	}

	// Goja 在 RunProgram 退出前已排空微任务队列，这里统一解包 async IIFE 或脚本显式返回的 Promise。
	if execErr == nil && resultVal != nil && resultVal.ExportType() == gojaPromiseType {
		if promise, ok := resultVal.Export().(*goja.Promise); ok {
			switch promise.State() {
			case goja.PromiseStateFulfilled:
				resultVal = promise.Result()
			case goja.PromiseStateRejected:
				resultVal = nil
				execErr = errors.New(formatJSValue(promise.Result()))
			case goja.PromiseStatePending:
				resultVal = nil
				execErr = errors.New("script returned an unresolved Promise (run_code has no async timers or external event loop)")
			}
		}
	}

	text := state.formatOutput(resultVal, execErr, runCtx.Err() != nil)
	return state.encodeToolResult(text)
}

// bindBuiltins 向沙箱 VM 注入 call、parallel、print 与 console.log，不暴露任何文件或网络能力。
func (s *codeModeState) bindBuiltins() error {
	if err := s.vm.Set("call", s.builtinCall); err != nil {
		return err
	}
	if err := s.vm.Set("parallel", s.builtinParallel); err != nil {
		return err
	}
	if err := s.vm.Set("print", s.builtinPrint); err != nil {
		return err
	}
	consoleObj := s.vm.NewObject()
	if err := consoleObj.Set("log", s.builtinPrint); err != nil {
		return err
	}
	return s.vm.Set("console", consoleObj)
}

// builtinPrint 实现脚本内的 print(...args) 与 console.log(...args)，超 1 MiB 立即不可捕获地中断脚本。
func (s *codeModeState) builtinPrint(call goja.FunctionCall) goja.Value {
	parts := make([]string, len(call.Arguments))
	for index, arg := range call.Arguments {
		parts[index] = formatJSValue(arg)
	}
	line := strings.Join(parts, " ")
	if !s.appendPrint(line) {
		s.vm.Interrupt(errCodeModePrintLimit)
	}
	return goja.Undefined()
}

// appendPrint 线程安全地追加一行输出；超过 1 MiB 上限时返回 false 触发中断。
func (s *codeModeState) appendPrint(line string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.printBuf.Len()+len(line)+1 > codeModeMaxPrintBytes {
		s.printExceed = true
		return false
	}
	if s.printBuf.Len() > 0 {
		s.printBuf.WriteByte('\n')
	}
	s.printBuf.WriteString(line)
	return true
}

// reserveCalls 在发起一次或一批子调用前预占额度，避免超过单次脚本工具调用总数上限。
func (s *codeModeState) reserveCalls(count int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.toolCalls+count > codeModeMaxToolCalls {
		return fmt.Errorf("exceeded maximum of %d tool calls per run_code execution", codeModeMaxToolCalls)
	}
	s.toolCalls += count
	return nil
}

// recordFatal 保存首个致命错误（如租约丢失或父上下文取消），级联取消当前批次并不可捕获地中断 VM。
func (s *codeModeState) recordFatal(err error) {
	s.mu.Lock()
	if s.fatalErr == nil {
		s.fatalErr = err
	}
	s.mu.Unlock()
	s.cancelRun()
	s.vm.Interrupt(err)
}

// getFatalErr 读取已记录的致命错误。
func (s *codeModeState) getFatalErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fatalErr
}

// appendBatchOutcome 按确定顺序合并一次或一批子调用的轨迹、图片和可见气泡。
func (s *codeModeState) appendBatchOutcome(records []codeModeCallRecord, channels []codeModeSideChannel) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trace = append(s.trace, records...)
	for _, ch := range channels {
		s.images = append(s.images, ch.images...)
		s.parts = append(s.parts, ch.parts...)
	}
}

// builtinCall 实现脚本内的 call(name, arguments={})：暂停 CPU 看门狗后同步执行单个工具并返回字符串。
func (s *codeModeState) builtinCall(call goja.FunctionCall) goja.Value {
	nameVal := call.Argument(0)
	if goja.IsUndefined(nameVal) || goja.IsNull(nameVal) {
		panic(s.vm.NewTypeError("call: tool name is required"))
	}
	name, ok := nameVal.Export().(string)
	if !ok {
		panic(s.vm.NewTypeError("call: tool name must be a string"))
	}
	tool, encodedArgs, err := resolveScriptToolCall(name, call.Argument(1))
	if err != nil {
		panic(s.vm.NewTypeError(err.Error()))
	}
	if err := s.reserveCalls(1); err != nil {
		panic(s.vm.NewGoError(err))
	}

	s.watchdog.pause()
	text, side, record, fatalErr := s.invokeOne(tool, encodedArgs)
	if fatalErr != nil {
		s.recordFatal(fatalErr)
		return goja.Undefined()
	}
	s.appendBatchOutcome([]codeModeCallRecord{record}, []codeModeSideChannel{side})
	s.watchdog.resume()
	return s.vm.ToValue(text)
}

// parallelSpec 描述 parallel(...) 批次中已校验完毕的单条调用。
type parallelSpec struct {
	tool      Tool
	arguments string
}

// builtinParallel 实现脚本内的 parallel(calls)：暂停 CPU 看门狗后有界并发执行多个工具，严格按输入顺序返回字符串数组。
func (s *codeModeState) builtinParallel(call goja.FunctionCall) goja.Value {
	callsVal := call.Argument(0)
	arr, ok := callsVal.(*goja.Object)
	if !ok || arr.ClassName() != "Array" {
		panic(s.vm.NewTypeError("parallel: calls must be an array"))
	}
	length := int(arr.Get("length").ToInteger())
	if length > codeModeMaxParallelSize {
		panic(s.vm.NewTypeError(fmt.Sprintf("parallel: at most %d calls per batch", codeModeMaxParallelSize)))
	}
	if length == 0 {
		return s.vm.NewArray()
	}

	specs := make([]parallelSpec, 0, length)
	for index := range length {
		item := arr.Get(strconv.Itoa(index))
		name, rawArgs, err := unpackParallelItem(item)
		if err != nil {
			panic(s.vm.NewTypeError(err.Error()))
		}
		tool, encodedArgs, err := resolveScriptToolCall(name, rawArgs)
		if err != nil {
			panic(s.vm.NewTypeError(err.Error()))
		}
		specs = append(specs, parallelSpec{tool: tool, arguments: encodedArgs})
	}
	if err := s.reserveCalls(len(specs)); err != nil {
		panic(s.vm.NewGoError(err))
	}

	s.watchdog.pause()
	outputs := make([]string, len(specs))
	records := make([]codeModeCallRecord, len(specs))
	channels := make([]codeModeSideChannel, len(specs))

	sem := make(chan struct{}, codeModeMaxConcurrency)
	var wg sync.WaitGroup
	for index, spec := range specs {
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-s.runCtx.Done():
				return
			}
			text, side, record, fatalErr := s.invokeOne(spec.tool, spec.arguments)
			if fatalErr != nil {
				s.recordFatal(fatalErr)
				return
			}
			outputs[index] = text
			records[index] = record
			channels[index] = side
		})
	}
	wg.Wait()

	if fatal := s.getFatalErr(); fatal != nil {
		return goja.Undefined()
	}
	if s.runCtx.Err() != nil {
		return goja.Undefined()
	}

	s.appendBatchOutcome(records, channels)
	s.watchdog.resume()

	jsValues := make([]any, len(outputs))
	for index, text := range outputs {
		jsValues[index] = text
	}
	return s.vm.NewArray(jsValues...)
}

// invokeOne 通过回调执行单个工具，剥离并收集其中的多模态图片与可见气泡，向脚本返回确定性的纯文本字符串。
func (s *codeModeState) invokeOne(tool Tool, arguments string) (string, codeModeSideChannel, codeModeCallRecord, error) {
	if s.runCtx.Err() != nil {
		return "", codeModeSideChannel{}, codeModeCallRecord{}, s.runCtx.Err()
	}
	raw, fatalErr := s.runner(s.runCtx, tool, arguments)
	if fatalErr != nil {
		return "", codeModeSideChannel{}, codeModeCallRecord{}, fatalErr
	}
	text, side := extractSideChannel(tool, raw)
	record := codeModeCallRecord{
		name:   tool.Name,
		failed: strings.HasPrefix(strings.TrimSpace(text), "Error:"),
	}
	return text, side, record, nil
}

// resolveScriptToolCall 校验工具名与参数，并将 JS 参数对象编码为合法 JSON 字符串。
func resolveScriptToolCall(rawName string, rawArgs goja.Value) (Tool, string, error) {
	name := strings.TrimSpace(rawName)
	if name == "" {
		return Tool{}, "", errors.New("tool name must not be empty")
	}
	if name == RunCodeName || name == CallToolName {
		return Tool{}, "", fmt.Errorf("cannot call %s inside run_code; invoke the target tool directly by name", name)
	}
	tool, ok := ByName(name)
	if !ok {
		return Tool{}, "", fmt.Errorf("tool not available: %s", name)
	}
	encodedArgs, err := encodeJSArguments(rawArgs)
	if err != nil {
		return Tool{}, "", fmt.Errorf("%s arguments: %w", name, err)
	}
	return tool, encodedArgs, nil
}

// encodeJSArguments 将 JS 传入的工具参数编码为 JSON 对象字符串；兼容 undefined/null、普通对象或已是 JSON 对象的字符串。
func encodeJSArguments(rawArgs goja.Value) (string, error) {
	if rawArgs == nil || goja.IsUndefined(rawArgs) || goja.IsNull(rawArgs) {
		return "{}", nil
	}
	if str, ok := rawArgs.Export().(string); ok {
		trimmed := strings.TrimSpace(str)
		if trimmed == "" {
			return "{}", nil
		}
		if !strings.HasPrefix(trimmed, "{") || !json.Valid([]byte(trimmed)) {
			return "", errors.New("string arguments must be a valid JSON object")
		}
		return trimmed, nil
	}
	obj, ok := rawArgs.(*goja.Object)
	if !ok || obj.ClassName() == "Array" {
		return "", errors.New("expected a plain object")
	}
	encoded, err := obj.MarshalJSON()
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(string(encoded))
	if !strings.HasPrefix(trimmed, "{") {
		return "", errors.New("arguments must serialize to a JSON object")
	}
	return trimmed, nil
}

// unpackParallelItem 解析 parallel 数组中的单项，支持 [name, arguments] 数组或 {name, arguments} 对象。
func unpackParallelItem(item goja.Value) (string, goja.Value, error) {
	obj, ok := item.(*goja.Object)
	if !ok {
		return "", nil, errors.New("parallel item must be [name, arguments] or {name, arguments}")
	}
	if obj.ClassName() == "Array" {
		n := int(obj.Get("length").ToInteger())
		if n < 1 || n > 2 {
			return "", nil, errors.New("parallel array item must be [name] or [name, arguments]")
		}
		name, ok := obj.Get("0").Export().(string)
		if !ok {
			return "", nil, errors.New("parallel item tool name must be a string")
		}
		if n == 2 {
			return name, obj.Get("1"), nil
		}
		return name, goja.Undefined(), nil
	}
	nameVal := obj.Get("name")
	if goja.IsUndefined(nameVal) || goja.IsNull(nameVal) {
		return "", nil, errors.New("parallel object item requires \"name\"")
	}
	name, ok := nameVal.Export().(string)
	if !ok {
		return "", nil, errors.New("parallel item \"name\" must be a string")
	}
	return name, obj.Get("arguments"), nil
}

// formatJSValue 将 JS 值转为可读文本：对象与数组优先序列化为 JSON，避免输出无意义的 [object Object]。
func formatJSValue(val goja.Value) string {
	if val == nil || goja.IsUndefined(val) {
		return "undefined"
	}
	if goja.IsNull(val) {
		return "null"
	}
	if obj, ok := val.(*goja.Object); ok {
		if obj.ClassName() == "Error" {
			if stack := obj.Get("stack"); stack != nil && !goja.IsUndefined(stack) && !goja.IsNull(stack) {
				if text := strings.TrimSpace(stack.String()); text != "" {
					return text
				}
			}
			return obj.String()
		}
		if encoded, err := obj.MarshalJSON(); err == nil && len(encoded) > 0 {
			return string(encoded)
		}
	}
	return val.String()
}

// extractSideChannel 按目标工具声明的能力拆分纯文本结果与侧信道载荷（多模态图片块和可见聊天气泡）。
func extractSideChannel(tool Tool, raw string) (string, codeModeSideChannel) {
	trimmed := strings.TrimSpace(raw)
	var side codeModeSideChannel

	if tool.UserVisibleParts && strings.HasPrefix(trimmed, "{") {
		var envelope struct {
			Content string            `json:"content"`
			Parts   []json.RawMessage `json:"parts"`
		}
		if json.Unmarshal([]byte(trimmed), &envelope) == nil && len(envelope.Parts) > 0 {
			side.parts = envelope.Parts
			return envelope.Content, side
		}
	}

	if tool.ContentArray && strings.HasPrefix(trimmed, "[") {
		var items []json.RawMessage
		if json.Unmarshal([]byte(trimmed), &items) == nil {
			texts := make([]string, 0, len(items))
			for _, item := range items {
				var block struct {
					Type string `json:"type"`
					Text string `json:"text"`
				}
				if json.Unmarshal(item, &block) == nil && block.Type == "text" {
					texts = append(texts, block.Text)
					continue
				}
				side.images = append(side.images, item)
			}
			return strings.Join(texts, "\n"), side
		}
	}

	return raw, side
}

// formatOutput 汇总脚本的 print 输出或末行表达式结果；出错或无输出时附带已完成的调用轨迹，帮助模型定位已完成步骤避免重复副作用。
func (s *codeModeState) formatOutput(resultVal goja.Value, execErr error, timedOut bool) string {
	s.mu.Lock()
	printed := s.printBuf.String()
	trace := append([]codeModeCallRecord(nil), s.trace...)
	printExceed := s.printExceed
	cpuExceed := s.cpuExceed
	s.mu.Unlock()

	if execErr == nil && !printExceed && !cpuExceed {
		if printed != "" {
			return printed
		}
		if resultVal != nil && !goja.IsUndefined(resultVal) && !goja.IsNull(resultVal) {
			return formatJSValue(resultVal)
		}
		if len(trace) == 0 {
			return "Script finished with no output and no tool calls."
		}
		return "Script finished with no print output.\nCompleted calls: " + formatCallTrace(trace)
	}

	var b strings.Builder
	switch {
	case printExceed || errors.Is(execErr, errCodeModePrintLimit):
		b.WriteString("Error: run_code print output exceeded the 1 MiB limit.")
	case cpuExceed || errors.Is(execErr, errCodeModeCPULimit):
		b.WriteString("Error: run_code exceeded the 5s JavaScript CPU budget (possible infinite loop).")
	case timedOut || errors.Is(execErr, errCodeModeTimeout):
		b.WriteString("Error: run_code timed out after 4 minutes.")
	default:
		var jsErr *goja.Exception
		if errors.As(execErr, &jsErr) {
			b.WriteString("Error: ")
			b.WriteString(strings.TrimSpace(jsErr.String()))
		} else {
			b.WriteString("Error: ")
			b.WriteString(execErr.Error())
		}
	}
	if len(trace) > 0 {
		b.WriteString("\n\n[Completed tool calls before error]\n")
		b.WriteString(formatCallTrace(trace))
	}
	if printed != "" {
		b.WriteString("\n\n[Output printed before error]\n")
		b.WriteString(printed)
	}
	return b.String()
}

// formatCallTrace 将已完成的子调用压缩为一行紧凑轨迹，明确标出成功或失败。
func formatCallTrace(trace []codeModeCallRecord) string {
	entries := make([]string, 0, len(trace))
	for index, item := range trace {
		status := "ok"
		if item.failed {
			status = "error"
		}
		entries = append(entries, fmt.Sprintf("%d. %s (%s)", index+1, item.name, status))
	}
	return strings.Join(entries, ", ")
}

// encodeToolResult 将最终文本与侧信道图片、可见气泡按 prepareToolResultMessage 约定编码。
func (s *codeModeState) encodeToolResult(text string) (string, error) {
	s.mu.Lock()
	images := append([]json.RawMessage(nil), s.images...)
	parts := append([]json.RawMessage(nil), s.parts...)
	s.mu.Unlock()

	var contentValue any = text
	if len(images) > 0 {
		blocks := make([]any, 0, len(images)+1)
		blocks = append(blocks, map[string]string{"type": "text", "text": text})
		for _, img := range images {
			blocks = append(blocks, img)
		}
		contentValue = blocks
	}

	if len(parts) > 0 {
		encoded, err := json.Marshal(map[string]any{
			"content": contentValue,
			"parts":   parts,
		})
		return string(encoded), err
	}
	if len(images) > 0 {
		encoded, err := json.Marshal(contentValue)
		return string(encoded), err
	}
	return text, nil
}
