package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestFixturesRunWithIsolatedInputsAndMeteredMocks(t *testing.T) {
	script := `return function(ctx, args)
		previous = (previous or 0) + 1
		if ctx.hp < args.retreat_hp and ctx.retreat(ctx.hp, nil, args.opts) then
			return status, previous, nil
		end
		return "failure", previous, nil
	end`
	const fixtures = `{"cases":[
		{"name":"low HP","globals":{"status":"running"},
		 "args":[{"hp":20,"retreat":{"$mock":"retreat"}},{"retreat_hp":30,"opts":[true]}],
		 "calls":[{"mock":"retreat","args":[20,null,[true]],"returns":[true],
		           "execution_units":150,"memory_bytes":1000}],
		 "returns":["running",1,null]},
		{"name":"healthy","args":[{"hp":80,"retreat":{"$mock":"retreat"}},{"retreat_hp":30}],
		 "returns":["failure",1,null]},
		{"name":"quota at callback","limits":{"execution_units":80},
		 "args":[{"hp":20,"retreat":{"$mock":"retreat"}},{"retreat_hp":30,"opts":[true]}],
		 "calls":[{"mock":"retreat","args":[20,null,[true]],"execution_units":100}],
		 "error":"execution_limit_exceeded"}
	]}`
	path := filepath.Join(t.TempDir(), "cases.json")
	require.NoError(t, os.WriteFile(path, []byte(fixtures), 0o600))
	result := invokeJSON(t, script, "test", "-", "--cases", path)
	require.Zero(t, result.code, result.stdout)
	require.Len(t, result.Cases, 3)
	low, healthy, quota := result.Cases[0], result.Cases[1], result.Cases[2]
	assert.Equal(t, "low HP", low.Name)
	assert.GreaterOrEqual(t, low.Usage.ExecutionUnits, healthy.Usage.ExecutionUnits+150)
	assert.GreaterOrEqual(t, low.Usage.MemoryBytes, healthy.Usage.MemoryBytes+1000)
	assert.Equal(t, uint64(80), quota.Limits.ExecutionUnits)
	require.NotNil(t, quota.Error)
	assert.Equal(t, "execution_limit_exceeded", quota.Error.Code)
}

func TestFixturesReportMultipleFailuresAndContinue(t *testing.T) {
	script := `return function(first, second, mode)
		if mode == "wrong order" then pcall(second, "hello")
		elseif mode == "unexpected" then pcall(first)
		elseif mode == "wrong args" then pcall(first, 1.0)
		elseif mode == "invalid args" then pcall(first, function() end) end
		return 1
	end`
	fixtures := `{"cases":[
		{"name":"wrong order","args":[{"$mock":"a"},{"$mock":"b"},"wrong order"],
		 "returns":[1],"calls":[{"mock":"a"},{"mock":"b"}]},
		{"name":"unexpected","args":[{"$mock":"a"},null,"unexpected"],"returns":[1]},
		{"name":"wrong args","args":[{"$mock":"a"},null,"wrong args"],"returns":[1],
		 "calls":[{"mock":"a","args":[1]}]},
		{"name":"invalid args","args":[{"$mock":"a"},null,"invalid args"],"returns":[1]},
		{"name":"missing","args":[{"$mock":"a"}],"returns":[1],"calls":[{"mock":"a"}]},
		{"name":"mismatch","returns":[1.0]},
		{"name":"pass","returns":[1]}
	]}`
	result := invokeJSON(t, fixtures, "test", "-e", script, "--cases", "-")
	require.Equal(t, 1, result.code)
	require.Len(t, result.Cases, 7)
	for i, code := range []string{
		"unexpected_mock_call", "unexpected_mock_call", "unexpected_mock_call",
		"unexpected_mock_call", "missing_mock_call", "return_mismatch",
	} {
		entry := result.Cases[i]
		require.NotEmpty(t, entry.Diagnostics)
		assert.False(t, entry.OK)
		assert.Equal(t, code, entry.Diagnostics[0].Code)
	}
	assert.True(t, result.Cases[6].OK)
}

func TestExpectedQuotaErrorStillRejectsInvalidMockArguments(t *testing.T) {
	script := `return function(mock)
		pcall(mock, function() end)
		while true do end
	end`
	fixtures := `{"cases":[{"name":"loop after invalid call","args":[{"$mock":"m"}],
		"limits":{"execution_units":100},"error":"execution_limit_exceeded"}]}`
	result := invokeJSON(t, fixtures, "test", "-e", script, "--cases", "-")
	require.Equal(t, 1, result.code)
	require.Len(t, result.Cases, 1)
	entry := result.Cases[0]
	require.NotNil(t, entry.Error)
	assert.Equal(t, "execution_limit_exceeded", entry.Error.Code)
	require.Len(t, entry.Diagnostics, 1)
	assert.Equal(t, "unexpected_mock_call", entry.Diagnostics[0].Code)
}

func TestFixtureExpectationsFollowLuaNilTableSemantics(t *testing.T) {
	script := `return function() return {x = nil}, {}, {42, nil}, nil end`
	fixtures := `{"cases":[{"name":"table shapes","returns":[{"x":null},[],[42,null],null]}]}`
	result := invokeJSON(t, fixtures, "test", "-e", script, "--cases", "-")
	require.Zero(t, result.code, result.stdout)
}

func TestFixturesRejectInvalidInput(t *testing.T) {
	for _, fixtures := range []string{
		`{"cases":[]}`,
		`{"cases":[{"name":"x","return":[]}]}`,
		`{"cases":[{"name":"x","returns":[]},{"name":"x","returns":[]}]}`,
		`{"cases":[{"name":"x","returns":[],"error":"runtime_error"}]}`,
		`{"cases":[{"name":"x","returns":[],"calls":[{"mock":"missing"}]}]}`,
		`{"cases":[{"name":"x","returns":[9223372036854775808]}]}`,
		`{"cases":[{"name":"x","returns":[[null,1]]}]}`,
		`{"cases":[{"name":"x","returns":[]}]} {}`,
		`{"cases":[{"name":"x","args":[{"$mock":"m"}],"calls":[{"mock":"m","returns":[{"$mock":"sub"}]}],"returns":[]}]}`,
		`{"cases":[{"name":"x","args":[{"$mock":"m"}],"calls":[{"mock":"m","returns":[{"fn":{"$mock":"sub"}}]}],"returns":[]}]}`,
	} {
		result := invokeJSON(t, fixtures, "test", "-e", "return function() end", "--cases", "-")
		require.Equal(t, 1, result.code)
		require.Len(t, result.Diagnostics, 1)
		assert.Equal(t, "invalid_cases", result.Diagnostics[0].Code)
		assert.Empty(t, result.Cases)
	}
}

func TestFixturesExpectedHostArgumentErrorHasNoSpuriousDiagnostic(t *testing.T) {
	script := `return function(mock, mode)
		if mode == "func" then
			mock(function() end)
		elseif mode == "tostring" then
			local value = setmetatable({}, { __tostring = function() mock(function() end) end })
			tostring(value)
		elseif mode == "close" then
			local guard <close> = setmetatable({}, { __close = function() mock(function() end) end })
			error("body")
		elseif mode == "close_then_ok" then
			local first <close> = setmetatable({}, { __close = function() end })
			local second <close> = setmetatable({}, { __close = function() mock(function() end) end })
			error("body")
		elseif mode == "close_tostring_then_ok" then
			local first <close> = setmetatable({}, { __close = function() end })
			local second <close> = setmetatable({}, {
				__close = function()
					local value = setmetatable({}, { __tostring = function() mock(function() end) end })
					tostring(value)
				end,
			})
			error("body")
		elseif mode == "deep" then
			local nested = {}
			for i = 1, 35 do
				nested = { child = nested }
			end
			mock(nested)
		end
	end`
	fixtures := `{"cases":[
		{"name":"expected unsupported arg","args":[{"$mock":"m"},"func"],"error":"unsupported_value"},
		{"name":"expected unsupported arg via tostring","args":[{"$mock":"m"},"tostring"],"error":"unsupported_value"},
		{"name":"expected unsupported arg during close","args":[{"$mock":"m"},"close"],"error":"unsupported_value"},
		{"name":"expected unsupported arg preserved across close","args":[{"$mock":"m"},"close_then_ok"],"error":"unsupported_value"},
		{"name":"expected tostring arg preserved across close","args":[{"$mock":"m"},"close_tostring_then_ok"],"error":"unsupported_value"},
		{"name":"expected nesting arg","args":[{"$mock":"m"},"deep"],"error":"nesting_too_deep"}
	]}`
	result := invokeJSON(t, fixtures, "test", "-e", script, "--cases", "-")
	require.Zero(t, result.code, result.stdout)
	require.Len(t, result.Cases, 6)
	for index, wantCode := range []string{"unsupported_value", "unsupported_value", "unsupported_value", "unsupported_value", "unsupported_value", "nesting_too_deep"} {
		entry := result.Cases[index]
		assert.True(t, entry.OK)
		assert.Empty(t, entry.Diagnostics)
		require.NotNil(t, entry.Error)
		assert.Equal(t, wantCode, entry.Error.Code)
	}

	// A Lua chunk named "[Go]" with a local function named "pcall" must not be mistaken for built-in pcall.
	goNamedPath := filepath.Join(t.TempDir(), "[Go]")
	require.NoError(t, os.WriteFile(goNamedPath, []byte(`return function(mock)
		local function pcall()
			mock(function() end)
		end
		pcall()
	end`), 0o600))
	goNamedResult := invokeJSON(t, `{"cases":[{"name":"lua pcall","args":[{"$mock":"m"}],"error":"unsupported_value"}]}`,
		"test", goNamedPath, "--cases", "-")
	require.Zero(t, goNamedResult.code, goNamedResult.stdout)
	require.Len(t, goNamedResult.Cases, 1)
	assert.True(t, goNamedResult.Cases[0].OK)
	assert.Empty(t, goNamedResult.Cases[0].Diagnostics)

	// A matching mock call made during <close> unwinding of an expected argument error must pass.
	cleanupScript := `return function(bad, cleanup)
		local guard <close> = setmetatable({}, { __close = function() cleanup() end })
		bad(function() end)
	end`
	cleanupResult := invokeJSON(t, `{"cases":[{"name":"expected close cleanup call","args":[{"$mock":"bad"},{"$mock":"cleanup"}],"calls":[{"mock":"cleanup"}],"error":"unsupported_value"}]}`,
		"test", "-e", cleanupScript, "--cases", "-")
	require.Zero(t, cleanupResult.code, cleanupResult.stdout)
	require.Len(t, cleanupResult.Cases, 1)
	assert.True(t, cleanupResult.Cases[0].OK)
	assert.Empty(t, cleanupResult.Cases[0].Diagnostics)
}

func TestFixturesAllowOrdinaryObjectWithMockFieldInCallReturns(t *testing.T) {
	script := `return function(mock) return mock() end`
	fixtures := `{"cases":[
		{"name":"ordinary object with $mock field",
		 "args":[{"$mock":"m"}],
		 "calls":[{"mock":"m","returns":[{"$mock":42,"status":"ok"}]}],
		 "returns":[{"$mock":42,"status":"ok"}]}
	]}`
	result := invokeJSON(t, fixtures, "test", "-e", script, "--cases", "-")
	require.Zero(t, result.code, result.stdout)
	require.Len(t, result.Cases, 1)
	assert.True(t, result.Cases[0].OK)
}

func TestFixturesMultipleInvalidMockCallsFailExpectedArgumentError(t *testing.T) {
	script := `return function(m, n)
		pcall(m, function() end)
		pcall(n, function() end)
	end`
	fixtures := `{"cases":[
		{"name":"two invalid mock calls","args":[{"$mock":"m"},{"$mock":"n"}],"error":"unsupported_value"}
	]}`
	result := invokeJSON(t, fixtures, "test", "-e", script, "--cases", "-")
	require.Equal(t, 1, result.code)
	require.Len(t, result.Cases, 1)
	entry := result.Cases[0]
	assert.False(t, entry.OK)
	require.Len(t, entry.Diagnostics, 1)
	assert.Equal(t, "unexpected_mock_call", entry.Diagnostics[0].Code)
}

func TestFixturesOutOfOrderInvalidMockCallBeforeListedCallFails(t *testing.T) {
	script := `return function(listed, extra)
		pcall(extra, function() end)
		listed()
		return 1
	end`
	fixtures := `{"cases":[
		{"name":"extra invalid call before listed call",
		 "args":[{"$mock":"listed"},{"$mock":"extra"}],
		 "calls":[{"mock":"listed"}],
		 "error":"unsupported_value"}
	]}`
	result := invokeJSON(t, fixtures, "test", "-e", script, "--cases", "-")
	require.Equal(t, 1, result.code)
	require.Len(t, result.Cases, 1)
	entry := result.Cases[0]
	assert.False(t, entry.OK)
	require.Len(t, entry.Diagnostics, 1)
	assert.Equal(t, "unexpected_mock_call", entry.Diagnostics[0].Code)
}

func TestFixturesCaughtInvalidMockCallFollowedByUnrelatedErrorFails(t *testing.T) {
	for _, script := range []string{
		`return function(mock)
			pcall(mock, function() end)
			error("unrelated failure")
		end`,
		`return function(mock)
			pcall(mock, function() end)
			error("normalization failed: luascript: unsupported Lua value: function", 0)
		end`,
		`return function(mock)
			pcall(tostring, setmetatable({}, {__tostring = function() mock(function() end) end}))
			error("normalization failed: luascript: unsupported Lua value: function", 0)
		end`,
		`return function(mock)
			local guard <close> = setmetatable({}, {
				__close = function(_, reason)
					error("close failed: " .. tostring(reason), 0)
				end,
			})
			mock(function() end)
		end`,
		`return function(mock)
			do
				local first <close> = setmetatable({}, {
					__close = function()
						error("close failed", 0)
					end,
				})
				local second <close> = setmetatable({}, {
					__close = function()
						mock(function() end)
					end,
				})
			end
		end`,
	} {
		fixtures := `{"cases":[
			{"name":"invalid mock call then unrelated error",
			 "args":[{"$mock":"m"}],
			 "error":"unsupported_value"}
		]}`
		result := invokeJSON(t, fixtures, "test", "-e", script, "--cases", "-")
		require.Equal(t, 1, result.code)
		require.Len(t, result.Cases, 1)
		entry := result.Cases[0]
		assert.False(t, entry.OK)
		require.NotNil(t, entry.Error)
		assert.Equal(t, "runtime_error", entry.Error.Code)
		codes := make([]string, len(entry.Diagnostics))
		for index, item := range entry.Diagnostics {
			codes[index] = item.Code
		}
		assert.Contains(t, codes, "unexpected_mock_call")
	}

	// Expecting runtime_error when an earlier mock call was caught must report runtime_error consistently
	// and fail only with unexpected_mock_call (no false expected_error mismatch).
	expectedRuntimeScript := `return function(mock)
		pcall(mock, function() end)
		error("unrelated failure", 0)
	end`
	expectedRuntimeResult := invokeJSON(t, `{"cases":[{"name":"expected runtime after caught mock","args":[{"$mock":"m"}],"error":"runtime_error"}]}`,
		"test", "-e", expectedRuntimeScript, "--cases", "-")
	require.Equal(t, 1, expectedRuntimeResult.code)
	require.Len(t, expectedRuntimeResult.Cases, 1)
	assert.False(t, expectedRuntimeResult.Cases[0].OK)
	require.NotNil(t, expectedRuntimeResult.Cases[0].Error)
	assert.Equal(t, "runtime_error", expectedRuntimeResult.Cases[0].Error.Code)
	assert.Equal(t, "unrelated failure", expectedRuntimeResult.Cases[0].Error.Message)
	require.Len(t, expectedRuntimeResult.Cases[0].Diagnostics, 1)
	assert.Equal(t, "unexpected_mock_call", expectedRuntimeResult.Cases[0].Diagnostics[0].Code)

	// Caught invalid mock call inside a pcall close handler followed by error() must fail even if mock is named "error".
	caughtCloseScript := `return function(mock)
		pcall(function()
			local guard <close> = setmetatable({}, {
				__close = function() mock(function() end) end,
			})
			error("body")
		end)
		error("luascript: unsupported Lua value: function", 0)
	end`
	caughtCloseResult := invokeJSON(t, `{"cases":[{"name":"caught close mock","args":[{"$mock":"error"}],"error":"unsupported_value"}]}`,
		"test", "-e", caughtCloseScript, "--cases", "-")
	require.Equal(t, 1, caughtCloseResult.code)
	require.Len(t, caughtCloseResult.Cases, 1)
	assert.False(t, caughtCloseResult.Cases[0].OK)
	require.NotNil(t, caughtCloseResult.Cases[0].Error)
	assert.Equal(t, "runtime_error", caughtCloseResult.Cases[0].Error.Code)
	assert.Equal(t, "unexpected_mock_call", caughtCloseResult.Cases[0].Diagnostics[len(caughtCloseResult.Cases[0].Diagnostics)-1].Code)

	// An earlier <close> handler replacing a later <close> handler's mock argument error must fail even on the same line when mock is named "error".
	replacedCloseScript := `return function(mock)
		local first <close> = setmetatable({}, { __close = function() error("luascript: unsupported Lua value: function") end }); local second <close> = setmetatable({}, { __close = function() mock(function() end) end })
		error("body", 0)
	end`
	replacedCloseResult := invokeJSON(t, `{"cases":[{"name":"replaced close mock","args":[{"$mock":"error"}],"error":"unsupported_value"}]}`,
		"test", "-e", replacedCloseScript, "--cases", "-")
	require.Equal(t, 1, replacedCloseResult.code)
	require.Len(t, replacedCloseResult.Cases, 1)
	assert.False(t, replacedCloseResult.Cases[0].OK)
	require.NotNil(t, replacedCloseResult.Cases[0].Error)
	assert.Equal(t, "runtime_error", replacedCloseResult.Cases[0].Error.Code)
	assert.Equal(t, "unexpected_mock_call", replacedCloseResult.Cases[0].Diagnostics[len(replacedCloseResult.Cases[0].Diagnostics)-1].Code)

	// Exhausting execution quota inside a <close> handler after an invalid mock call must report the quota failure.
	quotaCloseScript := `return function(bad)
		local guard <close> = setmetatable({}, { __close = function() while true do end end })
		bad(function() end)
	end`
	quotaCloseResult := invokeJSON(t, `{"cases":[{"name":"quota during close","args":[{"$mock":"bad"}],"limits":{"execution_units":500},"error":"unsupported_value"}]}`,
		"test", "-e", quotaCloseScript, "--cases", "-")
	require.Equal(t, 1, quotaCloseResult.code)
	require.Len(t, quotaCloseResult.Cases, 1)
	assert.False(t, quotaCloseResult.Cases[0].OK)
	require.NotNil(t, quotaCloseResult.Cases[0].Error)
	assert.Equal(t, "execution_limit_exceeded", quotaCloseResult.Cases[0].Error.Code)

	// A noncallable __close replacement error during unwinding must fail the case.
	nonCallableCloseScript := `return function(bad)
		local mt = { __close = function() end }
		local guard <close> = setmetatable({}, mt)
		mt.__close = true
		bad(function() end)
	end`
	nonCallableResult := invokeJSON(t, `{"cases":[{"name":"noncallable close","args":[{"$mock":"bad"}],"error":"unsupported_value"}]}`,
		"test", "-e", nonCallableCloseScript, "--cases", "-")
	require.Equal(t, 1, nonCallableResult.code)
	require.Len(t, nonCallableResult.Cases, 1)
	assert.False(t, nonCallableResult.Cases[0].OK)
	require.NotNil(t, nonCallableResult.Cases[0].Error)
	assert.Equal(t, "runtime_error", nonCallableResult.Cases[0].Error.Code)
	assert.Equal(t, "unexpected_mock_call", nonCallableResult.Cases[0].Diagnostics[len(nonCallableResult.Cases[0].Diagnostics)-1].Code)
}

func TestFixturesReportRealErrorAfterCaughtInvalidMockArg(t *testing.T) {
	t.Run("execution limit exceeded after caught invalid mock arg", func(t *testing.T) {
		script := `return function(mock)
			pcall(mock, function() end)
			while true do end
		end`
		fixtures := `{"cases":[{"name":"quota after invalid mock","args":[{"$mock":"m"}],
			"limits":{"execution_units":100},"returns":[1]}]}`
		result := invokeJSON(t, fixtures, "test", "-e", script, "--cases", "-")
		require.Equal(t, 1, result.code)
		require.Len(t, result.Cases, 1)
		entry := result.Cases[0]
		assert.False(t, entry.OK)
		require.NotNil(t, entry.Error)
		assert.Equal(t, "execution_limit_exceeded", entry.Error.Code)
		codes := make([]string, len(entry.Diagnostics))
		for i, item := range entry.Diagnostics {
			codes[i] = item.Code
		}
		assert.Contains(t, codes, "execution_limit_exceeded")
		assert.Contains(t, codes, "unexpected_mock_call")
	})

	t.Run("runtime error after caught invalid mock arg", func(t *testing.T) {
		script := `return function(mock)
			pcall(mock, function() end)
			error("real crash")
		end`
		fixtures := `{"cases":[{"name":"crash after invalid mock","args":[{"$mock":"m"}],"returns":[1]}]}`
		result := invokeJSON(t, fixtures, "test", "-e", script, "--cases", "-")
		require.Equal(t, 1, result.code)
		require.Len(t, result.Cases, 1)
		entry := result.Cases[0]
		assert.False(t, entry.OK)
		require.NotNil(t, entry.Error)
		assert.Equal(t, "runtime_error", entry.Error.Code)
		codes := make([]string, len(entry.Diagnostics))
		for i, item := range entry.Diagnostics {
			codes[i] = item.Code
		}
		assert.Contains(t, codes, "runtime_error")
		assert.Contains(t, codes, "unexpected_mock_call")
	})

	t.Run("two caught invalid mock args do not duplicate diagnostics", func(t *testing.T) {
		script := `return function(m, n)
			pcall(m, function() end)
			pcall(n, function() end)
		end`
		fixtures := `{"cases":[{"name":"two caught invalid mocks","args":[{"$mock":"m"},{"$mock":"n"}],"returns":[]}]}`
		result := invokeJSON(t, fixtures, "test", "-e", script, "--cases", "-")
		require.Equal(t, 1, result.code)
		require.Len(t, result.Cases, 1)
		entry := result.Cases[0]
		assert.False(t, entry.OK)
		require.Len(t, entry.Diagnostics, 1)
		assert.Equal(t, "unexpected_mock_call", entry.Diagnostics[0].Code)
	})
}

func TestFixturesRejectOversizedCasesInput(t *testing.T) {
	payload := `{"cases":[{"name":"a","returns":[1]}]}`
	cases, err := loadCasesWithLimit(strings.NewReader(payload), "-", luascript.DefaultLimits(), int64(len(payload)))
	require.NoError(t, err)
	require.Len(t, cases, 1)

	_, err = loadCasesWithLimit(strings.NewReader(payload), "-", luascript.DefaultLimits(), int64(len(payload)-1))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds maximum allowed size")

	// Trailing data past the size bound must also be rejected.
	_, err = loadCasesWithLimit(strings.NewReader(payload+"  "), "-", luascript.DefaultLimits(), int64(len(payload)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds maximum allowed size")

	// Malformed JSON on an open stdin pipe must fail immediately without waiting for EOF.
	pipeReader, pipeWriter := io.Pipe()
	defer func() {
		_ = pipeWriter.Close()
		_ = pipeReader.Close()
	}()
	done := make(chan error, 1)
	go func() {
		_, loadErr := loadCasesWithLimit(pipeReader, "-", luascript.DefaultLimits(), defaultMaxCasesBytes)
		done <- loadErr
	}()
	_, writeErr := pipeWriter.Write([]byte("!"))
	require.NoError(t, writeErr)
	select {
	case loadErr := <-done:
		require.Error(t, loadErr)
	case <-time.After(2 * time.Second):
		t.Fatal("loadCasesWithLimit blocked on malformed JSON while stdin remained open")
	}
}

func TestFixturesRejectMockMarkerInExpectations(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fixtures string
	}{
		{
			name:     "returns top-level",
			fixtures: `{"cases":[{"name":"n","returns":[{"$mock":"q"}]}]}`,
		},
		{
			name:     "returns nested in table",
			fixtures: `{"cases":[{"name":"n","returns":[{"fn":{"$mock":"q"}}]}]}`,
		},
		{
			name:     "returns nested in list",
			fixtures: `{"cases":[{"name":"n","returns":[[{"$mock":"q"}]]}]}`,
		},
		{
			name:     "call args top-level",
			fixtures: `{"cases":[{"name":"n","args":[{"$mock":"m"}],"calls":[{"mock":"m","args":[{"$mock":"q"}]}],"returns":[]}]}`,
		},
		{
			name:     "call args nested",
			fixtures: `{"cases":[{"name":"n","args":[{"$mock":"m"}],"calls":[{"mock":"m","args":[{"fn":{"$mock":"q"}}]}],"returns":[]}]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := invokeJSON(t, tc.fixtures, "test", "-e", "return function() return 1 end", "--cases", "-")
			require.Equal(t, 1, result.code)
			require.Len(t, result.Diagnostics, 1)
			assert.Equal(t, "invalid_cases", result.Diagnostics[0].Code)
			assert.Contains(t, result.Diagnostics[0].Message, "$mock is only allowed in case args and globals")
			assert.Empty(t, result.Cases)
		})
	}
}

func TestFixturesSeedAndCLISeedOverride(t *testing.T) {
	script := `return function()
		return math.random(0), math.random(100)
	end`
	fixtures := `{"cases":[
		{"name":"inherits cli seed","returns":[-1276290044721465627, 50]},
		{"name":"overrides with zero","seed":0,"returns":[4554719557422691265, 9]},
		{"name":"overrides with custom seed","seed":42,"returns":[-1276290044721465627, 50]}
	]}`
	result := invokeJSON(t, fixtures, "test", "--seed", "42", "-e", script, "--cases", "-")
	require.Zero(t, result.code, result.stdout)
	require.Len(t, result.Cases, 3)

	require.NotNil(t, result.Cases[0].Seed)
	assert.Equal(t, uint64(42), *result.Cases[0].Seed)
	require.NotNil(t, result.Cases[1].Seed)
	assert.Equal(t, uint64(0), *result.Cases[1].Seed)
	require.NotNil(t, result.Cases[2].Seed)
	assert.Equal(t, uint64(42), *result.Cases[2].Seed)

	invalidFixtures := `{"cases":[{"name":"bad seed","seed":-1,"returns":[]}]}`
	badResult := invokeJSON(t, invalidFixtures, "test", "-e", script, "--cases", "-")
	require.Equal(t, 1, badResult.code)
	require.Len(t, badResult.Diagnostics, 1)
	assert.Equal(t, "invalid_cases", badResult.Diagnostics[0].Code)
}

func TestFixturesHandleIdentityMethodsAndReturns(t *testing.T) {
	script := `return function(mob, same_mob, lookup)
		local tbl = {}
		tbl[mob] = "marked"
		local before = mob:hp()
		local after = mob:take_damage(10)
		local looked = lookup()
		return mob, mob == same_mob, mob == looked, tbl[same_mob], tbl[looked], before, after
	end`
	fixtures := `{"cases":[
		{
			"name": "mob handle round-trip and methods",
			"args": [
				{"$handle": "goblin-1", "type": "Mob", "methods": {"hp": "mob_hp", "take_damage": "mob_take_damage"}},
				{"$handle": "goblin-1", "type": "Mob", "methods": {"hp": "mob_hp", "take_damage": "mob_take_damage"}},
				{"$mock": "lookup"}
			],
			"calls": [
				{
					"mock": "mob_hp",
					"args": [{"$handle": "goblin-1", "type": "Mob"}],
					"returns": [40],
					"execution_units": 25
				},
				{
					"mock": "mob_take_damage",
					"args": [{"$handle": "goblin-1", "type": "Mob"}, 10],
					"returns": [30],
					"execution_units": 50
				},
				{
					"mock": "lookup",
					"args": [],
					"returns": [
						{"$handle": "goblin-1", "type": "Mob", "methods": {"hp": "mob_hp", "take_damage": "mob_take_damage"}}
					]
				}
			],
			"returns": [
				{"$handle": "goblin-1", "type": "Mob"},
				true,
				true,
				"marked",
				"marked",
				40,
				30
			]
		}
	]}`

	result := invokeJSON(t, fixtures, "test", "-e", script, "--cases", "-")
	require.Zero(t, result.code, result.stdout)
	require.Len(t, result.Cases, 1)
	assert.True(t, result.Cases[0].OK)
}

func TestFixturesHandleInGlobalsAndReturnedFromCall(t *testing.T) {
	script := `return function()
		local spawned = spawn()
		return hero:name(), spawned:name(), spawned
	end`
	fixtures := `{"cases":[
		{
			"name": "global and returned handle",
			"globals": {
				"hero": {"$handle": "hero-1", "type": "Hero", "methods": {"name": "hero_name"}},
				"spawn": {"$mock": "spawn"}
			},
			"calls": [
				{
					"mock": "spawn",
					"args": [],
					"returns": [{"$handle": "slime-1", "type": "Mob", "methods": {"name": "mob_name"}}]
				},
				{
					"mock": "hero_name",
					"args": [{"$handle": "hero-1", "type": "Hero"}],
					"returns": ["Aria"]
				},
				{
					"mock": "mob_name",
					"args": [{"$handle": "slime-1", "type": "Mob"}],
					"returns": ["Slime"]
				}
			],
			"returns": ["Aria", "Slime", {"$handle": "slime-1", "type": "Mob"}]
		}
	]}`
	result := invokeJSON(t, fixtures, "test", "-e", script, "--cases", "-")
	require.Zero(t, result.code, result.stdout)
	require.Len(t, result.Cases, 1)
	assert.True(t, result.Cases[0].OK)
}

func TestFixturesRejectInvalidHandleMarkers(t *testing.T) {
	for _, fixtures := range []string{
		`{"cases":[{"name":"empty id","args":[{"$handle":"","type":"Mob"}],"returns":[]}]}`,
		`{"cases":[{"name":"non-string id","args":[{"$handle":1,"type":"Mob"}],"returns":[]}]}`,
		`{"cases":[{"name":"missing type","args":[{"$handle":"g1"}],"returns":[]}]}`,
		`{"cases":[{"name":"empty type","args":[{"$handle":"g1","type":""}],"returns":[]}]}`,
		`{"cases":[{"name":"extra field","args":[{"$handle":"g1","type":"Mob","extra":1}],"returns":[]}]}`,
		`{"cases":[{"name":"methods in returns","returns":[{"$handle":"g1","type":"Mob","methods":{"hp":"m"}}]}]}`,
		`{"cases":[{"name":"methods in call args","args":[{"$mock":"f"}],"calls":[{"mock":"f","args":[{"$handle":"g1","type":"Mob","methods":{"hp":"m"}}]}],"returns":[]}]}`,
		`{"cases":[{"name":"non-object methods","args":[{"$handle":"g1","type":"Mob","methods":["hp"]}],"returns":[]}]}`,
		`{"cases":[{"name":"empty method name","args":[{"$handle":"g1","type":"Mob","methods":{"":"m"}}],"returns":[]}]}`,
		`{"cases":[{"name":"empty mock name","args":[{"$handle":"g1","type":"Mob","methods":{"hp":""}}],"returns":[]}]}`,
	} {
		result := invokeJSON(t, fixtures, "test", "-e", "return function() end", "--cases", "-")
		require.Equal(t, 1, result.code, fixtures)
		require.Len(t, result.Diagnostics, 1)
		assert.Equal(t, "invalid_cases", result.Diagnostics[0].Code)
		assert.Empty(t, result.Cases)
	}
}

func TestDescribeIncludesHandleTypes(t *testing.T) {
	result := invokeJSON(t, "", "describe")
	require.Zero(t, result.code, result.stdout)
	require.NotNil(t, result.Capabilities)
	assert.NotNil(t, result.Capabilities.HandleTypes)
	assert.Empty(t, result.Capabilities.HandleTypes)
	assert.Contains(t, result.stdout, `"handle_types":[]`)

	var out strings.Builder
	info := *result.Capabilities
	info.HandleTypes = []string{"Mob", "Tile"}
	require.NoError(t, info.writeText(&out))
	assert.Contains(t, out.String(), "Handle types: Mob, Tile\n")
}
