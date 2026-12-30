package cli

import "testing"

func TestDecodeLargeJSONFloatsAcrossBackends(t *testing.T) {
	runPortableExecutionCase(t, `import trb/std/json
record Amount
  values: Hash<String, Array<Float?>> @json("a~/b")
  count: Integer
end
def floating(source: String)
  number := JSON.decode<Float>(source) catch |error|
    puts(error.path + ":" + error.message)
    return
  end
  text := JSON.encode(number) catch |error|
    puts(error.message)
    return
  end
  puts(text)
end
def amounts(source: String)
  rows := JSON.decode<Array<Amount>>(source) catch |error|
    puts(error.path + ":" + error.message)
    return
  end
  encoded := JSON.encode(rows) catch |error|
    puts(error.message)
    return
  end
  puts(encoded)
end
def integer(source: String)
  number := JSON.decode<Integer>(source) catch |error|
    puts(error.path + ":" + error.message)
    return
  end
  puts(number)
end
def untyped(source: String)
  _number := JSON.parse(source) catch |error|
    puts(error.path + ":" + error.message)
    return
  end
  puts("unexpected success")
end
def main()
  text := JSON.encode<Float>(100000000000000000000.0) catch |error|
    puts(error.message)
    return
  end
  floating(text)
  floating("1e20")
  floating("9007199254740993")
  floating("-9007199254740995")
  floating("1e400")
  amounts("[{\"a~/b\":{\"k\":[null,1e20,-100000000000000000000]},\"count\":1}]")
  amounts("[{\"a~/b\":{\"x/y~\":[0,1e400]},\"count\":1}]")
  amounts("[{\"a~/b\":{},\"count\":1e20}]")
  amounts("[{\"a~/b\":{},\"other/field~\":[1e20],\"count\":1}]")
  amounts("[{\"a~/b\":{\"k\":{\"0\":1e20}},\"count\":1}]")
  integer("9007199254740991")
  integer("100000000000000000000")
  integer("1e20")
  untyped("{\"n\":[1e20]}")
end
`, `100000000000000000000
100000000000000000000
9007199254740992
-9007199254740996
:JSON number is not finite
[{"a~/b":{"k":[null,100000000000000000000,-100000000000000000000]},"count":1}]
/0/a~0~1b/x~1y~0/1:JSON number is not finite
/0/count:JSON integer is outside the portable range
/0/other~1field~0/0:JSON integer is outside the portable range
/0/a~0~1b/k/0:JSON integer is outside the portable range
9007199254740991
:JSON integer is outside the portable range
:JSON integer is outside the portable range
/n/0:JSON integer is outside the portable range
`, "")
}

func TestDecodeFloatRepresentationsAcrossBackends(t *testing.T) {
	runPortableExecutionCase(t, `import trb/std/json
newtype Measure = Float
alias Scale = Float
record Sample
  level: Measure
  scale: Scale?
  values: Hash<String, Float> @json("__proto__")
end
def main()
  sample := JSON.decode<Sample>("{\"level\":1e20,\"scale\":9007199254740993,\"__proto__\":{\"__proto__\":1e20}}") catch |error|
    puts(error.message)
    return
  end
  puts(sample.level.value() == 100000000000000000000.0)
  puts(sample.values.fetch("__proto__") == 100000000000000000000.0)
  scale := sample.scale
  if scale != nil
    puts(scale == 9007199254740992.0)
  end
  widened := JSON.decode<Integer | Float>("1e20") catch |error|
    puts(error.message)
    return
  end
  puts(widened == 100000000000000000000.0)
end
`, "true\ntrue\ntrue\ntrue\n", "")
}
