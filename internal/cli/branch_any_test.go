package cli

import "testing"

func TestExpectedAnyPreservesBranchValues(t *testing.T) {
	runPortableExecutionCase(t, `def show(value: Any)
	puts(value)
end
def choose(yes: Boolean): Any
	return yes ? 1 : 0.5
end
def main()
	yes := [1].size() == 1
	x: Any := yes ? 1 : 0.5
	y: Any := if yes
		1
	else
		0.5
	end
	z: Any := case 1
	when 1
		1
	else
		0.5
	end
	a: Array<Any> := [yes ? 1 : 0.5, yes ? 0.5 : 1]
	h: Hash<String, Any> := {"a" => yes ? 1 : 0.5}
	puts(x)
	puts(y)
	puts(z)
	puts(a)
	puts(h["a"])
	show(yes ? 1 : 0.5)
	puts(choose(yes))
	puts(choose(false))
	f: Float := yes ? 1 : 0.5
	g := yes ? 1 : 0.5
	puts(f)
	puts(g)
end
`, "1\n1\n1\n[1, 0.5]\n1\n1\n1\n0.5\n1.0\n1.0\n", "")
}
