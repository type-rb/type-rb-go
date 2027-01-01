package cli

import "testing"

func TestJSONConversionOrder(t *testing.T) {
	runPortableExecutionCase(t, `import trb/std/json
import trb/std/jsonc
def path(source: String)
	_value := JSON.parse(source) catch |error|
		puts(error.path)
		return
	end
	puts("ok")
end
def typed(source: String)
	_value := JSON.decode<Hash<String, Integer>>(source) catch |error|
		puts(error.path)
		return
	end
end
def main()
	typed("{\"2\":1e400,\"10\":9007199254740992}")
	path("{\"z\":1e400,\"a\":[0,{\"2\":1e400,\"10\":9007199254740992},1e400]}")
	path("{\"～\":1e400,\"😀\":1e400}")
	path("{\"0\":1e400,\"/~\":1e400}")
	path("{\"a\":1e400,\"a\":1}")
	path("{\"a\":1e400,\"a\":1,\"b\":1e400}")
	_item := JSONC.parse("{/* comment */\"z\":1e400,\"a\":1e400}") catch |error|
		puts(error.path)
		return
	end
end
`, "/10\n/a/1/10\n/😀\n/~1~0\nok\n/b\n/a\n", "")
}
