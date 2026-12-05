package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strconv"
	"strings"

	"github.com/cafecito-games/luascript/internal/vm"
	"github.com/cafecito-games/luascript/pkg/luascript"
)

const defaultMaxCasesBytes int64 = 10 << 20

type fixtureFile struct {
	Modules map[string]string `json:"modules"`
	Cases   []fixtureCase     `json:"cases"`
}

type fixtureCase struct {
	Name    string            `json:"name"`
	Modules map[string]string `json:"modules"`
	Args    []any             `json:"args"`
	Globals map[string]any    `json:"globals"`
	Limits  fixtureLimits     `json:"limits"`
	Seed    *uint64           `json:"seed"`
	Calls   []fixtureCall     `json:"calls"`
	Returns *[]any            `json:"returns"`
	Error   string            `json:"error"`
}

type fixtureLimits struct {
	ExecutionUnits *uint64 `json:"execution_units"`
	MemoryBytes    *uint64 `json:"memory_bytes"`
}

type fixtureCall struct {
	Mock           string `json:"mock"`
	Args           []any  `json:"args"`
	Returns        []any  `json:"returns"`
	ExecutionUnits uint64 `json:"execution_units"`
	MemoryBytes    uint64 `json:"memory_bytes"`
}

type caseReport struct {
	Name        string               `json:"name"`
	OK          bool                 `json:"ok"`
	Limits      *limitReport         `json:"limits"`
	Seed        *uint64              `json:"seed,omitempty"`
	Usage       *resourceUsage       `json:"usage"`
	Profile     []profileEntryReport `json:"profile,omitempty"`
	Returns     *[]encodedValue      `json:"returns,omitempty"`
	Error       *diagnostic          `json:"error,omitempty"`
	Diagnostics []diagnostic         `json:"diagnostics,omitempty"`
}

type preparedSuite struct {
	modules map[string]*luascript.Chunk
	cases   []*preparedCase
}

func executeTests(input io.Reader, opts options, chunk *luascript.Chunk, report *commandReport) int {
	compileOptions := luascript.CompileOptions{
		MaxSourceBytes: opts.limits.MaxSourceBytes,
		ReservedGlobal: opts.reservedGlobal,
	}
	var dirResolver *dirModuleResolver
	if opts.moduleRoot != "" {
		var err error
		dirResolver, err = newDirModuleResolver(opts.moduleRoot, compileOptions)
		if err != nil {
			report.fail("read_source", opts.moduleRoot, err)
			return 1
		}
	}
	suite, err := loadCasesWithOptions(input, opts.casesPath, opts.limits, compileOptions, defaultMaxCasesBytes)
	if err != nil {
		report.fail("invalid_cases", opts.casesPath, err)
		return 1
	}

	hasModules := dirResolver != nil || len(suite.modules) > 0
	if !hasModules {
		for _, test := range suite.cases {
			if len(test.modules) > 0 {
				hasModules = true
				break
			}
		}
	}

	vmOptions := luascript.VMOptions{Limits: opts.limits}
	var activeCaseModules map[string]*luascript.Chunk
	if hasModules {
		vmOptions.ModuleLoader = func(name string) (*luascript.Chunk, error) {
			if moduleChunk, ok := activeCaseModules[name]; ok {
				return moduleChunk, nil
			}
			if moduleChunk, ok := suite.modules[name]; ok {
				return moduleChunk, nil
			}
			if dirResolver != nil {
				return dirResolver.load(name)
			}
			return nil, nil
		}
	}

	instance, err := luascript.NewStrictVM(vmOptions)
	if err != nil {
		report.fail("runtime_error", chunk.Name(), err)
		return 1
	}
	for _, test := range suite.cases {
		activeCaseModules = test.modules
		result := test.run(instance, chunk, opts.seed, opts.profile)
		report.Cases = append(report.Cases, result)
		report.OK = report.OK && result.OK
	}
	activeCaseModules = nil
	if !report.OK {
		return 1
	}
	return 0
}

func loadCasesWithLimit(input io.Reader, path string, defaults luascript.Limits, limit int64) ([]*preparedCase, error) {
	suite, err := loadCasesWithOptions(input, path, defaults, defaults.CompileOptions(), limit)
	if err != nil {
		return nil, err
	}
	return suite.cases, nil
}

func loadCasesWithOptions(input io.Reader, path string, defaults luascript.Limits, compileOptions luascript.CompileOptions, limit int64) (*preparedSuite, error) {
	if path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer func() { _ = file.Close() }()
		input = file
	}
	bounded := &boundedReader{
		reader:    input,
		remaining: limit,
		limit:     limit,
	}
	decoder := json.NewDecoder(bounded)
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	var fixture fixtureFile
	if err := decoder.Decode(&fixture); err != nil {
		return nil, err
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, errors.New("expected one JSON document")
		}
		return nil, err
	}
	if len(fixture.Cases) == 0 {
		return nil, errors.New("provide at least one test case")
	}
	fileModules, err := compileFixtureModules(fixture.Modules, compileOptions)
	if err != nil {
		return nil, fmt.Errorf("modules: %w", err)
	}
	cases := make([]*preparedCase, 0, len(fixture.Cases))
	names := make(map[string]bool)
	for i, test := range fixture.Cases {
		if strings.TrimSpace(test.Name) == "" {
			return nil, fmt.Errorf("case %d requires a name", i+1)
		}
		if names[test.Name] {
			return nil, fmt.Errorf("duplicate case name %q", test.Name)
		}
		names[test.Name] = true
		prepared, err := test.prepare(defaults, compileOptions)
		if err != nil {
			return nil, fmt.Errorf("case %q: %w", test.Name, err)
		}
		cases = append(cases, prepared)
	}
	return &preparedSuite{
		modules: fileModules,
		cases:   cases,
	}, nil
}

func compileFixtureModules(sources map[string]string, compileOptions luascript.CompileOptions) (map[string]*luascript.Chunk, error) {
	if len(sources) == 0 {
		return nil, nil
	}
	compiled := make(map[string]*luascript.Chunk, len(sources))
	for _, name := range sortedKeys(sources) {
		if strings.TrimSpace(name) == "" {
			return nil, errors.New("module name must not be empty")
		}
		chunk, err := luascript.Compile(name, []byte(sources[name]), compileOptions)
		if err != nil {
			return nil, fmt.Errorf("module %q: %w", name, err)
		}
		compiled[name] = chunk
	}
	return compiled, nil
}

type boundedReader struct {
	reader    io.Reader
	remaining int64
	limit     int64
	exceeded  bool
}

func (bounded *boundedReader) Read(buf []byte) (int, error) {
	if bounded.exceeded {
		return 0, bounded.limitError()
	}
	if len(buf) == 0 {
		return 0, nil
	}
	if int64(len(buf)) > bounded.remaining+1 {
		buf = buf[:bounded.remaining+1]
	}
	n, err := bounded.reader.Read(buf)
	if int64(n) > bounded.remaining {
		bounded.remaining = 0
		bounded.exceeded = true
		return 0, bounded.limitError()
	}
	bounded.remaining -= int64(n)
	return n, err
}

func (bounded *boundedReader) limitError() error {
	return fmt.Errorf("cases input exceeds maximum allowed size of %d bytes", bounded.limit)
}

type preparedCase struct {
	name      string
	limits    luascript.Limits
	seed      *uint64
	modules   map[string]*luascript.Chunk
	args      []luascript.Value
	globals   map[string]luascript.Value
	returns   []encodedValue
	errorCode string
	mocks     mockCalls
}

func (test fixtureCase) prepare(defaults luascript.Limits, compileOptions luascript.CompileOptions) (*preparedCase, error) {
	if (test.Returns == nil) == (test.Error == "") {
		return nil, errors.New("set exactly one of returns (an array) or error (a diagnostic code)")
	}
	limits := defaults
	if test.Limits.ExecutionUnits != nil {
		limits.MaxExecutionUnits = *test.Limits.ExecutionUnits
	}
	if test.Limits.MemoryBytes != nil {
		limits.MaxMemoryBytes = *test.Limits.MemoryBytes
	}
	if err := limits.Validate(); err != nil {
		return nil, err
	}
	modules, err := compileFixtureModules(test.Modules, compileOptions)
	if err != nil {
		return nil, fmt.Errorf("modules: %w", err)
	}
	prepared := &preparedCase{name: test.Name, limits: limits, seed: test.Seed, modules: modules, errorCode: test.Error}
	handleTypes := make(map[string]*luascript.HandleType)
	builder := fixtureValues{
		mocks:       make(map[string]luascript.Value),
		allowMock:   true,
		callback:    prepared.mocks.call,
		handleTypes: handleTypes,
	}
	prepared.args, err = builder.list(test.Args, 0)
	if err != nil {
		return nil, fmt.Errorf("args: %w", err)
	}
	prepared.globals, err = builder.fields(test.Globals, 0)
	if err != nil {
		return nil, fmt.Errorf("globals: %w", err)
	}

	if test.Returns != nil {
		prepared.returns, err = fixtureExpected(*test.Returns)
		if err != nil {
			return nil, fmt.Errorf("returns: %w", err)
		}
	}
	callReturnBuilder := fixtureValues{
		mocks:       builder.mocks,
		allowMock:   false,
		callback:    prepared.mocks.call,
		handleTypes: handleTypes,
	}
	for i, call := range test.Calls {
		if _, ok := builder.mocks[call.Mock]; !ok {
			return nil, fmt.Errorf("call %d references undeclared mock %q", i+1, call.Mock)
		}
		args, err := fixtureExpected(call.Args)
		if err != nil {
			return nil, fmt.Errorf("call %d args: %w", i+1, err)
		}
		returns, err := callReturnBuilder.list(call.Returns, 0)
		if err != nil {
			return nil, fmt.Errorf("call %d returns: %w", i+1, err)
		}
		prepared.mocks.expected = append(prepared.mocks.expected, expectedCall{
			name:           call.Mock,
			args:           args,
			returns:        returns,
			executionUnits: call.ExecutionUnits,
			memoryBytes:    call.MemoryBytes,
		})
	}
	return prepared, nil
}

func (test *preparedCase) run(instance *luascript.VM, chunk *luascript.Chunk, defaultSeed uint64, profile bool) caseReport {
	seed := defaultSeed
	if test.seed != nil {
		seed = *test.seed
	}
	result := caseReport{Name: test.name, Limits: limitsReport(test.limits), Seed: &seed}
	var execution luascript.EvalResult
	var err error
	if instance.Limits() != test.limits {
		err = instance.Reset(test.limits)
	}
	if err == nil {
		execution, err = instance.Call(chunk, luascript.CallOptions{
			Globals:    test.globals,
			RandomSeed: seed,
			Profile:    profile,
		}, test.args...)
	}
	result.Usage = usageReport(execution.Usage)
	result.Profile = profileReport(execution.Profile)
	if err == nil {
		var values []encodedValue
		values, err = encodeValues(execution.Values)
		if err == nil {
			result.Returns = &values
		}
	}
	if err != nil {
		diagnostic := errorDiagnostic("runtime_error", chunk.Name(), err)
		result.Error = &diagnostic
	}
	var argumentError *luascript.HostArgumentError
	invalidMockArg := errors.As(err, &argumentError)
	standaloneArgumentError := isStandaloneHostArgumentError(err)
	expectedArgumentError := standaloneArgumentError && !argumentError.Caught &&
		test.errorCode != "" && result.Error != nil && result.Error.Code == test.errorCode &&
		errorCode(argumentError, "") == test.errorCode

	switch {
	case test.errorCode != "":
		if result.Error == nil {
			result.fail("expected_error", fmt.Sprintf("expected %s, script returned %s", test.errorCode, describeValues(*result.Returns)))
		} else if result.Error.Code != test.errorCode {
			result.Diagnostics = append(result.Diagnostics, *result.Error)
			result.fail("expected_error", fmt.Sprintf("expected %s, got %s", test.errorCode, result.Error.Code))
		}
	case result.Error != nil && !hasOnlyHostArgumentErrors(err):
		result.Diagnostics = append(result.Diagnostics, *result.Error)
	case result.Returns != nil && !reflect.DeepEqual(test.returns, *result.Returns):
		result.fail("return_mismatch", fmt.Sprintf("expected %s, got %s", describeValues(test.returns), describeValues(*result.Returns)))
	}
	if test.mocks.failure != nil {
		result.fail("unexpected_mock_call", test.mocks.failure.Error())
	} else if invalidMockArg && !expectedArgumentError {
		result.fail("unexpected_mock_call", argumentError.Error())
	} else if test.mocks.next < len(test.mocks.expected) {
		result.fail("missing_mock_call", fmt.Sprintf("expected call %d to mock %q", test.mocks.next+1, test.mocks.expected[test.mocks.next].name))
	}
	result.OK = len(result.Diagnostics) == 0
	return result
}

func isStandaloneHostArgumentError(err error) bool {
	if err == nil {
		return false
	}
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		return false
	}
	var argErr *luascript.HostArgumentError
	return errors.As(err, &argErr)
}

func hasOnlyHostArgumentErrors(err error) bool {
	if err == nil {
		return false
	}
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		unwrapped := joined.Unwrap()
		if len(unwrapped) == 0 {
			return false
		}
		for _, item := range unwrapped {
			if !hasOnlyHostArgumentErrors(item) {
				return false
			}
		}
		return true
	}
	var argErr *luascript.HostArgumentError
	return errors.As(err, &argErr)
}

func (result *caseReport) fail(code, message string) {
	result.Diagnostics = append(result.Diagnostics, diagnostic{Code: code, Message: message})
}

type expectedCall struct {
	name           string
	args           []encodedValue
	returns        []luascript.Value
	executionUnits uint64
	memoryBytes    uint64
}

type mockCalls struct {
	expected []expectedCall
	next     int
	failure  error
}

func (mocks *mockCalls) call(name string, call *luascript.HostCall) ([]luascript.Value, error) {
	if mocks.failure != nil {
		return nil, mocks.failure
	}
	if mocks.next >= len(mocks.expected) {
		mocks.failure = fmt.Errorf("unexpected call %d to mock %q", mocks.next+1, name)
		return nil, mocks.failure
	}
	expected := mocks.expected[mocks.next]
	if name != expected.name {
		mocks.failure = fmt.Errorf("call %d: expected mock %q, got %q", mocks.next+1, expected.name, name)
		return nil, mocks.failure
	}
	args, err := encodeValues(call.Args())
	if err != nil {
		mocks.failure = fmt.Errorf("mock %q: %w", name, err)
		return nil, mocks.failure
	}
	if !reflect.DeepEqual(expected.args, args) {
		mocks.failure = fmt.Errorf("call %d to mock %q: expected args %s, got %s",
			mocks.next+1, name, describeValues(expected.args), describeValues(args))
		return nil, mocks.failure
	}
	mocks.next++
	call.ChargeExecution(expected.executionUnits)
	call.ChargeMemory(expected.memoryBytes)
	return expected.returns, nil
}

func describeValues(values []encodedValue) string {
	data, _ := json.Marshal(values) // Encoded values always contain JSON-compatible types.
	return string(data)
}

type fixtureHandleRef struct {
	Type string
	ID   string
}

type fixtureValues struct {
	mocks       map[string]luascript.Value
	allowMock   bool
	callback    func(string, *luascript.HostCall) ([]luascript.Value, error)
	handleTypes map[string]*luascript.HandleType
	expectation bool
}

func fixtureExpected(items []any) ([]encodedValue, error) {
	values, err := (fixtureValues{
		expectation: true,
		handleTypes: make(map[string]*luascript.HandleType),
	}).list(items, 0)
	if err != nil {
		return nil, err
	}
	return encodeValues(values)
}

func (builder fixtureValues) list(items []any, depth int) ([]luascript.Value, error) {
	values := make([]luascript.Value, len(items))
	for i, item := range items {
		value, err := builder.value(item, depth)
		if err != nil {
			return nil, fmt.Errorf("item %d: %w", i+1, err)
		}
		values[i] = value
	}
	return values, nil
}

func (builder fixtureValues) fields(items map[string]any, depth int) (map[string]luascript.Value, error) {
	fields := make(map[string]luascript.Value, len(items))
	for _, key := range sortedKeys(items) {
		value, err := builder.value(items[key], depth)
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", key, err)
		}
		if builder.expectation && value.IsNil() {
			continue
		}
		fields[key] = value
	}
	return fields, nil
}

func (builder fixtureValues) value(item any, depth int) (luascript.Value, error) {
	if depth > vm.MaxValueDepth() {
		return luascript.Value{}, luascript.ErrNestingTooDeep
	}
	switch item := item.(type) {
	case nil:
		return luascript.Nil(), nil
	case bool:
		return luascript.Bool(item), nil
	case string:
		return luascript.String(item), nil
	case json.Number:
		if !strings.ContainsAny(string(item), ".eE") {
			number, err := item.Int64()
			if err != nil {
				return luascript.Value{}, fmt.Errorf("integer %s is outside the Lua int64 range", item)
			}
			return luascript.Int(number), nil
		}
		number, err := strconv.ParseFloat(string(item), 64)
		if err != nil {
			return luascript.Value{}, fmt.Errorf("invalid Lua float %s: %w", item, err)
		}
		return luascript.Float(number), nil
	case []any:
		items, err := builder.list(item, depth+1)
		if err != nil {
			return luascript.Value{}, err
		}
		if builder.expectation {
			// Nil entries are absent in Lua tables, including trailing nils.
			for len(items) > 0 && items[len(items)-1].IsNil() {
				items = items[:len(items)-1]
			}
			if len(items) == 0 {
				return luascript.FrozenTable(nil), nil
			}
			for _, item := range items {
				if item.IsNil() {
					return luascript.Value{}, errors.New("expected array would have sparse integer keys in Lua")
				}
			}
		}
		return luascript.FrozenList(items), nil
	case map[string]any:
		if marker, ok := item["$handle"]; ok {
			return builder.handleValue(marker, item)
		}
		if marker, ok := item["$mock"]; ok {
			if builder.allowMock {
				name, ok := marker.(string)
				if !ok || strings.TrimSpace(name) == "" || len(item) != 1 {
					return luascript.Value{}, errors.New("a mock must be an object with only a nonempty $mock name")
				}
				if value, ok := builder.mocks[name]; ok {
					return value, nil
				}
				callback := builder.callback
				value := luascript.Func(name, func(call *luascript.HostCall) ([]luascript.Value, error) {
					return callback(name, call)
				})
				builder.mocks[name] = value
				return value, nil
			}
			if name, ok := marker.(string); ok && strings.TrimSpace(name) != "" && len(item) == 1 {
				return luascript.Value{}, errors.New("$mock is only allowed in case args and globals")
			}
		}
		fields, err := builder.fields(item, depth+1)
		return luascript.FrozenTable(fields), err
	default:
		return luascript.Value{}, fmt.Errorf("unsupported JSON value %T", item)
	}
}

func (builder fixtureValues) handleValue(marker any, item map[string]any) (luascript.Value, error) {
	id, ok := marker.(string)
	if !ok || strings.TrimSpace(id) == "" {
		return luascript.Value{}, errors.New("$handle must be a nonempty string")
	}
	typeVal, hasType := item["type"]
	typeName, ok := typeVal.(string)
	if !hasType || !ok || strings.TrimSpace(typeName) == "" {
		return luascript.Value{}, errors.New("$handle requires a nonempty type string")
	}
	for key := range item {
		if key != "$handle" && key != "type" && key != "methods" {
			return luascript.Value{}, fmt.Errorf("unexpected field %q in $handle object", key)
		}
	}
	var methods map[string]string
	if rawMethods, hasMethods := item["methods"]; hasMethods {
		if builder.expectation {
			return luascript.Value{}, errors.New("$handle methods are not allowed in expectations")
		}
		methodMap, ok := rawMethods.(map[string]any)
		if !ok {
			return luascript.Value{}, errors.New("$handle methods must be an object mapping method names to mock names")
		}
		methods = make(map[string]string, len(methodMap))
		for methodName, rawMockName := range methodMap {
			if strings.TrimSpace(methodName) == "" {
				return luascript.Value{}, errors.New("$handle method name must not be empty")
			}
			mockName, ok := rawMockName.(string)
			if !ok || strings.TrimSpace(mockName) == "" {
				return luascript.Value{}, fmt.Errorf("$handle method %q must map to a nonempty mock name", methodName)
			}
			methods[methodName] = mockName
		}
	}

	var keyBuilder strings.Builder
	keyBuilder.WriteString(strconv.Itoa(len(typeName)))
	keyBuilder.WriteByte(':')
	keyBuilder.WriteString(typeName)
	for _, methodName := range sortedKeys(methods) {
		mockName := methods[methodName]
		keyBuilder.WriteByte('|')
		keyBuilder.WriteString(strconv.Itoa(len(methodName)))
		keyBuilder.WriteByte(':')
		keyBuilder.WriteString(methodName)
		keyBuilder.WriteByte('=')
		keyBuilder.WriteString(strconv.Itoa(len(mockName)))
		keyBuilder.WriteByte(':')
		keyBuilder.WriteString(mockName)
	}
	cacheKey := keyBuilder.String()

	handleType, ok := builder.handleTypes[cacheKey]
	if !ok {
		hostMethods := make(map[string]luascript.HostFunc, len(methods))
		for _, methodName := range sortedKeys(methods) {
			mockName := methods[methodName]
			callback := builder.callback
			boundMock := mockName
			if builder.mocks != nil {
				if _, exists := builder.mocks[boundMock]; !exists {
					builder.mocks[boundMock] = luascript.Func(boundMock, func(call *luascript.HostCall) ([]luascript.Value, error) {
						return callback(boundMock, call)
					})
				}
			}
			hostMethods[methodName] = func(call *luascript.HostCall) ([]luascript.Value, error) {
				return callback(boundMock, call)
			}
		}
		var err error
		handleType, err = luascript.NewHandleType(typeName, luascript.HandleTypeOptions{
			Methods: hostMethods,
		})
		if err != nil {
			return luascript.Value{}, err
		}
		if builder.handleTypes != nil {
			builder.handleTypes[cacheKey] = handleType
		}
	}
	return handleType.New(fixtureHandleRef{Type: typeName, ID: id}), nil
}
