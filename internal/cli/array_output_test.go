package cli

import (
	"path/filepath"
	"testing"
)

func TestNullableArrayAliasUsesArrayStorage(t *testing.T) {
	runPortableExecutionCase(t, `alias Names = Array<String>
alias List<T> = Array<T>
alias Counts = List<Integer>

def count(names: Names?): Integer
	if names == nil
		return 0
	end
	return names.size()
end

def items(present: Boolean): Counts?
	if present
		return [4]
	end
	return nil
end

def main()
	puts(count(["one"]))
	puts(count(nil))
	values: List<Integer>? := items(true)
	if values != nil
		puts(values[0])
	end
end
`, "1\n0\n4\n", "")
	runPortableExecutionFiles(t, map[string]string{
		"names.trb": `alias Names = Array<String>
`,
		"main.trb": `import { Names } from names

def show(values: Names?)
	if values != nil
		puts(values)
	end
end

def main()
	show(["name"])
	show(nil)
end
`,
	}, "[\"name\"]\n", "")
}

func TestArrayOutputThroughUnions(t *testing.T) {
	runPortableExecutionCase(t, `import trb/std/io

def show(value: Array<Integer> | String)
	IO.puts(value)
end

def nested(values: Array<Array<Integer> | String>)
	puts(values)
end

def mixed(values: Array<Integer | String>)
	puts(values)
end

def generic<T>(values: Array<T>)
	puts(values)
end

def scalar(value: String | Float)
	puts(value)
end

def number(value: Array<Integer> | Float)
	puts(value)
end

def main()
	show([3])
	show("text")
	puts([[1], []])
	puts([[], ["x", "y"]])
	nested([[1], "a"])
	mixed([1, "a\n\"b"])
	generic<String>(["a"])
	dynamic: Array<Any> := ["b"]
	puts(dynamic)
	scalar("text")
	scalar(8.0)
	number([8])
	number(8.0)
end
`, "[3]\ntext\n[[1], []]\n[[], [\"x\", \"y\"]]\n[[1], \"a\"]\n[1, \"a\\n\\\"b\"]\n[\"a\"]\n[\"b\"]\ntext\n8.0\n[8]\n8.0\n", "")

	// The REPL uses inspection for array elements. Compiled output keeps
	// whole Floats distinct unless both numeric array types erase to number[].
	filename := filepath.Join(t.TempDir(), "main.trb")
	writeTRBModeFile(t, filename, `def show(value: Array<Float> | Array<String>)
	puts(value)
end

def numbers(value: Array<Float> | Array<Integer>)
	puts(value)
end

def main()
	show([8.0, 0.5])
	show(["a\n", "b"])
	numbers([8.0])
	numbers([8])
end
`)
	for mode, whole := range map[string]string{"go": "8.0", "ruby": "8.0", "typescript": "8"} {
		t.Run(mode+"/numeric-arrays", func(t *testing.T) {
			requireWebServerRuntime(t, mode)
			status, stdout, stderr := runTRBModeCommand("run", "--mode", mode, filename)
			if status != 0 || stderr != "" || stdout != "[8.0, 0.5]\n[\"a\\n\", \"b\"]\n["+whole+"]\n[8]\n" {
				t.Fatalf("status=%d stdout=%q stderr=%s", status, stdout, stderr)
			}
		})
	}
}

func TestNullableArrayOutputEvaluatesOnce(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "main.trb")
	writeTRBModeFile(t, filename, `def read(mut calls: Array<Integer>): Array<Integer>?
	calls[0] += 1
	if calls[0] == 1
		return [1, -2]
	end
	return nil
end

def nested(value: Array<Integer?> | String)
	puts(value)
end

def main()
	mut calls := [0]
	puts(read(calls))
	puts(read(calls))
	puts(calls[0])
	items: Array<Integer?> := [1, nil]
	nested(items)
end
`)
	for mode, absent := range map[string]string{"go": "<nil>", "typescript": "null"} {
		t.Run(mode, func(t *testing.T) {
			requireWebServerRuntime(t, mode)
			status, stdout, stderr := runTRBModeCommand("run", "--mode", mode, filename)
			if status != 0 || stderr != "" || stdout != "[1, -2]\n"+absent+"\n2\n[1, "+absent+"]\n" {
				t.Fatalf("status=%d stdout=%q stderr=%s", status, stdout, stderr)
			}
		})
	}
}
