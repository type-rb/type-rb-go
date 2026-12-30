package cli

import "testing"

func TestGenericClassNullableArray(t *testing.T) {
	runPortableExecutionCase(t, `class Box<T>
	@value: T

	def initialize(value: T)
		@value = value
	end

	def get(present: Boolean): T?
		if present
			return @value
		end
		return nil
	end

	def echo(value: T?): T?
		return value
	end

	def pair<U>(value: T?, other: U?): T?
		if other != nil
			return value
		end
		return nil
	end
end

def display(box: Box<Array<String>>?)
	first := box&.get(true)
	if first != nil
		puts(first.size())
	end
	puts(box&.echo(["ok"]))
	puts(box&.echo(nil))
end

def main()
	mut items := ["a"]
	box := Box<Array<String>>.new(items)
	value := box.get(true)
	items.push("b")
	if value != nil
		puts(value.size())
	end
	puts(box.get(false))
	puts(box.pair<Array<Integer>>(["both"], [1]))
	display(box)
	display(nil)
end
`, "2\nnil\n[\"both\"]\n2\n[\"ok\"]\nnil\nnil\nnil\n", "")
}

func TestGenericClassNullableImports(t *testing.T) {
	runPortableExecutionFiles(t, map[string]string{
		"store.trb": `class Store<T>
	@value: T?

	def initialize(value: T?)
		@value = value
	end

	def get(): T?
		return @value
	end

	def choose(*, first: Boolean, value: T?): T?
		if first
			return @value
		end
		return value
	end
end
`,
		"main.trb": `import { Store } from store
alias Names = Store<Array<String>>
record Entry
	name: String
end
class Item
	def name(): String
		return "item"
	end
end
def main()
	store := Store<Array<String>?>.new(["a"])
	puts(store.get())
	puts(store.choose(value: nil, first: false))
	puts(store.choose(value: ["b"], first: false))
	puts(Store<Array<String>>.new(nil).get())
	puts(Names.new(["alias"]).get())
	hash := Store<Hash<String, String>>.new({"k" => "hash"}).get()
	if hash != nil
		puts(hash["k"])
	end
	entry := Store<Entry>.new(Entry.new(name: "entry")).get()
	if entry != nil
		puts(entry.name)
	end
	item := Store<Item>.new(Item.new()).get()
	if item != nil
		puts(item.name())
	end
	puts(Store<Integer?>.new(7).get())
	puts(Store<Integer?>.new(nil).get())
end
`,
	}, "[\"a\"]\nnil\n[\"b\"]\nnil\n[\"alias\"]\nhash\nentry\nitem\n7\nnil\n", "")
}
