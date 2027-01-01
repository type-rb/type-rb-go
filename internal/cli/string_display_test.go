package cli

import "testing"

func TestStringLiteralDisplay(t *testing.T) {
	runPortableExecutionCase(t, `def main()
	text := "\n\t\r\u0000\u0001\u0008\u001b\u007f\u0085\u009f\u00a0\u200b\ufeff\u2028\u2029"
	mark := "\"\\\#{x} 日本語😀 #$ #@"
	puts([text, mark])
	nested: Array<Any> := [[mark]]
	puts(nested)
	puts(mark)
end
`, `["\n\t\r\u0000\u0001\u0008\u001b\u007f\u0085\u009f\u00a0\u200b\ufeff\u2028\u2029", "\"\\\#{x} 日本語😀 #$ #@"]
[["\"\\\#{x} 日本語😀 #$ #@"]]
"\#{x} 日本語😀 #$ #@
`, "")
}
