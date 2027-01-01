package resolver

import (
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/identity"
	"github.com/type-rb/type-rb-go/internal/parser"
)

func TestClassContractsIsolateDuplicateNamesAndCycles(t *testing.T) {
	module := func(name, source string) Module {
		program, diagnostics := parser.Parse([]byte(source))
		if len(diagnostics) > 0 {
			t.Fatal(diagnostics)
		}
		return Module{Path: name, Filename: name + ".trb", Program: program}
	}
	catalog, diagnostics := NewCatalog([]Module{
		module("broken", "class Base < Child\nend\nclass Child < Base\nend\n"),
		module("valid", "class Base\n	def label(): String\n		return \"ok\"\n	end\nend\nclass Child < Base\nend\n"),
		module("other", "class Base\nend\nclass Child < Base\nend\n"),
	})
	if len(diagnostics) != 1 || len(diagnostics["broken.trb"]) != 1 || !strings.Contains(diagnostics["broken.trb"][0].Message, "inheritance cycle") {
		t.Fatalf("wrong cycle diagnostics: %+v", diagnostics)
	}
	if _, ok := catalog.Modules["other"].Exports["Child"].Members["label"]; ok {
		t.Fatal("a member escaped its declaring module")
	}
	got := catalog.Modules["valid"].Exports["Child"].Members["label"].DeclaringOwner
	if got != (identity.Declaration{Module: "valid", Name: "Base", Kind: identity.Class}) {
		t.Fatalf("inherited owner = %+v", got)
	}
}

func TestBindingExposesCanonicalDeclarationAndDispatchIdentity(t *testing.T) {
	imported := &Import{Path: "models", ModulePath: "models/index"}
	exported := &Export{Name: "Worker", Kind: ClassExport}
	member := &Member{Name: "values", Kind: FunctionExport, Class: false}
	binding := Binding{Import: imported, Name: member.Name, Export: exported, Member: member}

	wantOwner := identity.Declaration{Module: "models/index", Name: "Worker", Kind: identity.Class}
	if got := binding.DeclarationIdentity(); got != wantOwner {
		t.Fatalf("declaration identity = %#v, want %#v", got, wantOwner)
	}
	wantDispatch := identity.Dispatch{Owner: wantOwner, Name: "values", Class: false}
	if got := binding.DispatchIdentity(); got != wantDispatch {
		t.Fatalf("dispatch identity = %#v, want %#v", got, wantDispatch)
	}
}
