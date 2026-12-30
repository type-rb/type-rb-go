package checker

import (
	"github.com/type-rb/type-rb-go/internal/ast"
	"github.com/type-rb/type-rb-go/internal/callsignature"
	"github.com/type-rb/type-rb-go/internal/identity"
	"github.com/type-rb/type-rb-go/internal/resolver"
	"github.com/type-rb/type-rb-go/internal/types"
)

// A transparent class alias names the underlying constructor, not a new
// runtime class. Retain the class identity for lowering and argument checking.
func (c *Checker) aliasClassConstruction(typ types.Type) (ClassConstruction, bool) {
	if _, _, alias := c.aliasDefinition(typ); !alias {
		return ClassConstruction{}, false
	}
	target := c.canonicalType(c.expandAlias(typ, map[string]bool{}), c.activeTypeParameterSet())
	if target.Kind != types.Named || target.Nullable || target.Declaration.Kind != identity.Class {
		return ClassConstruction{}, false
	}
	if info := c.classes[target.Name]; info != nil && (target.Declaration.Empty() || info.declaration == target.Declaration) {
		target.Declaration = info.declaration
		return ClassConstruction{ResolvedType: target}, true
	}
	binding, found := c.resolution.ImportedTypeIdentity(target.Declaration)
	if !found || binding.Export == nil || binding.Export.Kind != resolver.ClassExport || binding.DeclarationIdentity() != target.Declaration {
		return ClassConstruction{}, false
	}
	c.markImportUsed(binding)
	return ClassConstruction{ResolvedType: target, TargetBinding: &binding}, true
}

func (c *Checker) checkAliasClassArguments(call *ast.CallExpression, construction ClassConstruction, actual []types.Type, sc *scope) {
	target := construction.ResolvedType
	if construction.TargetBinding != nil {
		binding := *construction.TargetBinding
		if len(target.Args) > 0 {
			c.checkImportedInitializer(call, binding, typeSubstitutions(binding.Export.TypeParameters, target.Args), actual)
		} else {
			c.checkImportedArguments(call, binding, actual, sc)
		}
		return
	}
	info := c.classes[target.Name]
	if info == nil || info.declaration != target.Declaration {
		return
	}
	initialize := info.methods["initialize"]
	if initialize == nil || len(target.Args) == 0 {
		c.checkArguments(call, initialize, actual)
		return
	}
	c.checkGenericInitializer(call, target.Name, initialize, typeSubstitutions(info.typeParameters, target.Args), actual)
}

// Direct and aliased construction share the same T? calling convention.
func (c *Checker) checkGenericInitializer(call *ast.CallExpression, name string, initialize *ast.MethodStatement, substitutions map[string]types.Type, actual []types.Type) {
	signature := c.signatureFromMethod(initialize)
	var nullable NullableCall
	nullable.capture(signature.parameters, types.Type{}, substitutions)
	for index := range signature.parameters {
		signature.parameters[index].Type = substituteType(signature.parameters[index].Type, substitutions)
	}
	names := make([]string, len(initialize.Parameters))
	for index, parameter := range initialize.Parameters {
		names[index] = parameter.Name
	}
	indexes := c.checkCallSignature(call.Span(), name+".new", signature.parameters, signature.variadic, call.Arguments, actual, names, nil)
	c.recordNullableCall(call, nullable, indexes)
	c.result.CallSignatures[call] = append([]callsignature.Parameter(nil), signature.parameters...)
}

func (c *Checker) checkImportedInitializer(call *ast.CallExpression, binding resolver.Binding, substitutions map[string]types.Type, actual []types.Type) {
	exported := binding.Export
	parameters := append([]callsignature.Parameter(nil), exported.Parameters...)
	for index := range parameters {
		parameters[index].Type = substituteType(parameters[index].Type, substitutions)
	}
	indexes := c.checkCallSignature(call.Span(), exported.Name+".new", parameters, exported.Variadic, call.Arguments, actual, nil, exported.ParameterResultBridges)
	if sourceBinding(binding) {
		var nullable NullableCall
		nullable.capture(exported.Parameters, types.Type{}, substitutions)
		c.recordNullableCall(call, nullable, indexes)
		c.result.CallSignatures[call] = c.canonicalContractSignature(parameters, binding.Import)
	}
}
