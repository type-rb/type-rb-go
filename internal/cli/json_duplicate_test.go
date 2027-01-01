package cli

import "testing"

func TestJSONDuplicateKeysKeepLastValue(t *testing.T) {
	runPortableExecutionCase(t, `import trb/std/json
def main()
	source := "{\"a\":1,\"a\":2}"
	value := JSON.parse(source) catch |error|
		puts(error.message)
		return
	end
	text := JSON.stringify(value) catch |error|
		puts(error.message)
		return
	end
	puts(text)
	fields := JSON.decode<Hash<String, Integer>>(source) catch |error|
		puts(error.message)
		return
	end
	puts(fields["a"])
end
`, "{\"a\":2}\n2\n", "")
}
