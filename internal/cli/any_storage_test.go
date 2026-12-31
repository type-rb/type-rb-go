package cli

import "testing"

func TestAnyStoragePreservesBranchValues(t *testing.T) {
	t.Run("mutators", func(t *testing.T) {
		runPortableExecutionCase(t, `def main()
	n := [1].size()
	yes := n == 1
	mut a: Array<Any> := []
	a.push(yes ? n : 0.5)
	a.unshift(yes ? 2 : 0.5)
	a.push(yes ? 0.5 : n)
	puts(a)
	mut f: Array<Float> := []
	f.push(yes ? n : 0.5)
	puts(f)
end
`, "[2, 1, 0.5]\n[1.0]\n", "")
	})
	t.Run("reassignment", func(t *testing.T) {
		runPortableExecutionCase(t, `def main()
	n := [1].size()
	mut w: Any := 0
	puts(w)
	w = "s"
	puts(w)
	w = n == 1 ? n : 0.5
	puts(w)
	mut label: Any := "word"
	puts(label)
	label = true
	puts(label)
	mut values: Any := [3]
	puts(values)
	values = 1.5
	puts(values)
end
`, "0\ns\n1\nword\ntrue\n[3]\n1.5\n", "")
	})
}
