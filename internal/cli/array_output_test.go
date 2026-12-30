package cli

import (
	"path/filepath"
	"strings"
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
	runPortableExecutionFiles(t, map[string]string{
		"output.trb": `def show<T>(value: T?)
	if value != nil
		puts(value)
	else
		puts("absent")
	end
end

def named<T>(*, label: String, value: T?)
	puts(label)
	show<T>(value)
end
`,
		"main.trb": `import { show, named } from output
alias Names = Array<String>

def optional<T>(value: T, present: Boolean): T?
	if present
		return value
	end
	return nil
end

def forward(values: Array<String>?)
	show<Array<String>>(values)
end

def concrete<T>(values: Array<T>?)
	if values != nil
		puts(values.size())
	end
end

def main()
	show<Integer>(2)
	show<Array<String>>(["a"])
	show<Array<String>>(nil)
	show<Array<String>>(optional<Array<String>>(["chain"], true))
	show<Array<String>>(optional<Array<String>>(["unused"], false))
	forward(["b"])
	forward(nil)
	named<Names>(value: ["c"], label: "named")
	concrete<String>(["d"])
end
`,
	}, "2\n[\"a\"]\nabsent\n[\"chain\"]\nabsent\n[\"b\"]\nabsent\nnamed\n[\"c\"]\n1\n", "")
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
	runPortableExecutionCase(t, `import trb/std/io
def show(value: Float?, name: String?)
    puts(value)
    IO.puts(name)
end
def main()
    show(nil, nil)
    show(8.0, "ok")
    puts(nil)
    mixed: Array<Any> := [1, nil, "nil"]
    puts(mixed)
end
`, "nil\nnil\n8.0\nok\nnil\n[1, nil, \"nil\"]\n", "")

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
	for _, mode := range []string{"go", "typescript", "ruby"} {
		t.Run(mode, func(t *testing.T) {
			requireWebServerRuntime(t, mode)
			status, stdout, stderr := runTRBModeCommand("run", "--mode", mode, filename)
			if status != 0 || stderr != "" || stdout != "[1, -2]\nnil\n2\n[1, nil]\n" {
				t.Fatalf("status=%d stdout=%q stderr=%s", status, stdout, stderr)
			}
		})
	}
}

func TestDynamicArrayOutput(t *testing.T) {
	t.Run("go/bytes", func(t *testing.T) {
		requireWebServerRuntime(t, "go")
		filename := filepath.Join(t.TempDir(), "main.trb")
		writeTRBModeFile(t, filename, `def show<T>(value: T)
	puts(value)
end

def optional<T>(value: T?)
	puts(value)
end

def dynamic(value: Any)
	puts(value)
end

def relay(value: Bytes?)
	dynamic(value)
	values: Array<Any> := ["ab".to_bytes(), value, [1, 2]]
	puts(values)
end

def main()
	show<Bytes>("ab".to_bytes())
	show<Bytes?>("xy".to_bytes())
	show<Bytes?>(nil)
	optional<Bytes>("xy".to_bytes())
	optional<Bytes>(nil)
	dynamic("ab".to_bytes())
	relay("xy".to_bytes())
	relay(nil)
end
`)
		status, stdout, stderr := runTRBModeCommand("run", "--mode", "go", filename)
		want := "[97 98]\n[120 121]\nnil\n[120 121]\nnil\n[97 98]\n" +
			"[120 121]\n[[97 98], [120 121], [1, 2]]\nnil\n[[97 98], nil, [1, 2]]\n"
		if status != 0 || stderr != "" || stdout != want {
			t.Fatalf("status=%d stdout=%q want=%q stderr=%s", status, stdout, want, stderr)
		}
	})

	filename := filepath.Join(t.TempDir(), "main.trb")
	writeTRBModeFile(t, filename, `def scalar<T>(value: T)
	puts(value)
end

def items<T>(values: Array<T>)
	puts(values)
end

def show(value: Any)
	puts(value)
end

def main()
	nested: Array<Any> := [[1], ["a"]]
	puts(nested)
	scalar<String>("a")
	scalar<Array<String>>(["a"])
	scalar<Float>(8.0)
	items<Float>([8.0])
	items<Array<String>>([["a"]])
	items<Integer>([1])
	show(["a"])
	show("a")
	show(8.0)
	floating: Array<Any> := [8.0, "a", true]
	puts(floating)
	values: Array<Array<Any>> := [[8.0], ["a"]]
	puts(values)
	shared := ["a"]
	repeated: Array<Any> := [shared, shared]
	puts(repeated)
	mut cycle: Array<Any> := []
	cycle.push(cycle)
	puts(cycle)
end
`)
	// TypeScript erases both T and Any. An integral number at this boundary
	// cannot be distinguished from a whole Float.
	for mode, whole := range map[string]string{"go": "8.0", "ruby": "8.0", "typescript": "8"} {
		t.Run(mode, func(t *testing.T) {
			requireWebServerRuntime(t, mode)
			status, stdout, stderr := runTRBModeCommand("run", "--mode", mode, filename)
			want := strings.Join([]string{
				`[[1], ["a"]]`, "a", `["a"]`, whole, "[" + whole + "]",
				`[["a"]]`, "[1]", `["a"]`, "a", whole, "[" + whole + `, "a", true]`,
				"[[" + whole + `], ["a"]]`, `[["a"], ["a"]]`, "[[...]]", "",
			}, "\n")
			if status != 0 || stderr != "" || stdout != want {
				t.Fatalf("status=%d stdout=%q want=%q stderr=%s", status, stdout, want, stderr)
			}
		})
	}
}

func TestPortableFloatArrayOutput(t *testing.T) {
	runPortableExecutionCase(t, `import trb/std/io

def show(values: Array<Float>?)
	IO.puts(values)
end

def union(values: Array<Float> | String)
	puts(values)
end

def main()
	values: Array<Float> := [-0.0, 100000000000000000000.0, 0.00001]
	puts(values)
	puts([values, values])
	show(values)
	show(nil)
	union(values)
	union("plain")
	nullable: Array<Float?> := [nil, -0.0, 0.00001]
	puts(nullable)
	mixed: Array<Float | String> := ["a", 0.00001, -0.0]
	puts(mixed)
	dynamic: Array<Any> := [0.00001, [0.00001], nil]
	puts(dynamic)
end
`, `[0.0, 100000000000000000000.0, 0.00001]
[[0.0, 100000000000000000000.0, 0.00001], [0.0, 100000000000000000000.0, 0.00001]]
[0.0, 100000000000000000000.0, 0.00001]
nil
[0.0, 100000000000000000000.0, 0.00001]
plain
[nil, 0.0, 0.00001]
["a", 0.00001, 0.0]
[0.00001, [0.00001], nil]
`, "")
}

func TestNullableValuesInAny(t *testing.T) {
	runPortableExecutionCase(t, `def check(value: Any?)
	puts(value == nil)
	if value != nil
		puts(value)
	end
end

def erase(value: Float?): Any
	return value
end

def display(i: Integer?, f: Float?, b: Boolean?, s: String?, a: Array<Integer>?)
	number: Any := f
	puts(number)
	puts([number])
	values: Array<Any> := [i, f, b, s, a]
	puts(values)
	check(i)
	check(erase(f))
	check(b)
	check(s)
	check(a)
	check(number)
	mut items: Array<Any> := []
	items.push(i)
	check(items[0])
	items.unshift(f)
	items[1] = b
	mut row: Hash<String, Any> := {}
	row["item"] = s
	check(items[0])
	check(items[1])
	check(row.fetch("item"))
end

def main()
	display(0, 0.25, false, "text", [3])
	display(nil, nil, nil, nil, nil)
end
`, `0.25
[0.25]
[0, 0.25, false, "text", [3]]
false
0
false
0.25
false
false
false
text
false
[3]
false
0.25
false
0
false
0.25
false
false
false
text
nil
[nil]
[nil, nil, nil, nil, nil]
true
true
true
true
true
true
true
true
true
true
`, "")
}

func TestNewtypeOutput(t *testing.T) {
	runPortableExecutionFiles(t, map[string]string{
		"labels.trb": `newtype Name = String
newtype Tags = Array<Name>
`,
		"main.trb": `import { Name, Tags } from labels
import trb/std/io
newtype Id = Integer
newtype Ratio = Float
newtype Score = Ratio

def main()
	ids: Array<Id?> := [Id.new(2), nil]
	puts(ids)
	puts(Name.new("hi"))
	puts([Name.new("hi")])
	IO.puts(Ratio.new(0.00001))
	puts([[Score.new(Ratio.new(8.0))]])
	tags := Tags.new([Name.new("a")])
	puts(tags)
	puts([tags])
	maybe: Array<Tags?> := [tags, nil]
	puts(maybe)
	mixed: Array<Name | Ratio | Tags> := [Name.new("x"), Ratio.new(8.0), tags]
	puts(mixed)
	dynamic: Array<Any> := [Name.new("x"), Id.new(3), Ratio.new(0.00000001), tags]
	puts(dynamic)
end
`,
	}, `[2, nil]
hi
["hi"]
0.00001
[[8.0]]
["a"]
[["a"]]
[["a"], nil]
["x", 8.0, ["a"]]
["x", 3, 0.00000001, ["a"]]
`, "")
}

func TestExactDynamicCollectionLiterals(t *testing.T) {
	runPortableExecutionCase(t, `def show(values: Array<Any>, row: Hash<String, Any>)
	puts(values)
	puts([row.fetch("n")])
end

def values(): Array<Any>
	return [3, 0.5]
end

def row(): Hash<String, Any>
	return {"f" => 0.5, "n" => 3}
end

def main()
	a: Array<Any> := [0.5, 3]
	h: Hash<String, Any> := {"n" => 3, "f" => 0.5}
	show(a, h)
	show([0.5, 3], {"f" => 0.5, "n" => 3})
	show(values(), row())
	rows: Array<Hash<String, Any>> := [{"n" => 3, "f" => 0.5}]
	groups: Hash<String, Array<Any>> := {"items" => [0.5, 3]}
	show(groups.fetch("items"), rows[0])
	floats: Array<Float> := [0.5, 3]
	puts(floats)
	puts([0.5, 3])
end
`, `[0.5, 3]
[3]
[0.5, 3]
[3]
[3, 0.5]
[3]
[0.5, 3]
[3]
[0.5, 3.0]
[0.5, 3.0]
`, "")
}

func TestGenericValuesInAny(t *testing.T) {
	runPortableExecutionCase(t, `class Holder<T>
	@item: T

	def initialize(item: T)
		@item = item
	end

	def boxed(): Any
		return @item
	end

	def wrap<U>(other: U): Any
		return other
	end
end

class Item
	def name(): String
		return "item"
	end
end

def erase<T>(value: T): Any
	return value
end

def absent(value: Any?): Boolean
	return value == nil
end

def hold(value: Any): Any?
	return value
end

def store<T>(value: T)
	direct: Any := value
	values: Array<Any> := [value]
	puts(absent(hold(direct)))
	puts(absent(hold(values[0])))
	puts(absent(value))
end

def main()
	reading: Integer? := nil
	puts(absent(hold(erase<Integer?>(reading))))
	puts(erase<Integer?>(reading))
	puts(erase<Integer?>(4))
	box := Holder<Integer?>.new(reading)
	puts(absent(box.boxed()))
	puts(absent(box.wrap<String?>(nil)))
	puts(absent(box.wrap<Boolean?>(false)))
	puts(Holder<Integer?>.new(0).boxed())
	store<Integer?>(reading)
	store<Integer?>(0)
	mut items := [1]
	value := erase<Array<Integer>?>(items)
	items.push(2)
	puts(value)
	puts(absent(erase<Array<Integer>?>(nil)))
	puts(absent(erase<Item?>(nil)))
	puts(absent(erase<Item?>(Item.new())))
end
`, `true
nil
4
true
true
false
0
true
true
true
false
false
false
[1, 2]
true
true
false
`, "")
}

func TestNullableUnionOutput(t *testing.T) {
	runPortableExecutionCase(t, `import trb/std/io

def show(value: Integer | String?)
	puts(value)
	case value
	when Integer(number)
		puts(number)
	else
		IO.puts(value)
	end
	values: Array<Integer | String?> := [value]
	puts(values)
end

def number(value: Float | String?)
	puts(value)
	puts([value])
end

def group(value: Array<Integer> | String?)
	puts(value)
	puts([value])
end

def text(flag: Boolean): Integer | String?
	if flag
		return "s"
	end
	return nil
end

def main()
	show(text(false))
	show(text(true))
	show(3)
	number(nil)
	number(2.0)
	group(nil)
	group([2])
end
`, `nil
nil
[nil]
s
s
["s"]
3
3
[3]
nil
[nil]
2.0
[2.0]
nil
[nil]
[2]
[[2]]
`, "")
}
