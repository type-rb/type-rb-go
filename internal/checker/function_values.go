package checker

import (
	"fmt"

	"github.com/type-rb/type-rb-go/internal/callsignature"
	"github.com/type-rb/type-rb-go/internal/token"
	"github.com/type-rb/type-rb-go/internal/types"
)

func (c *Checker) requireFunctionWrapper(span token.Span, name string) types.Type {
	c.error(span, fmt.Sprintf("function %s requires an explicit fn wrapper to be used as a value", name))
	return invalidType()
}

// A function value has the same required positional signature as an authored
// fn. Other declaration call forms need an explicit fn adapter.
func (c *Checker) namedFunctionValueType(span token.Span, name string, signature methodSignature, generic bool) types.Type {
	if generic || signature.variadic {
		return c.requireFunctionWrapper(span, name)
	}
	parameters := make([]types.Type, len(signature.parameters))
	for index, parameter := range signature.parameters {
		if parameter.Kind != callsignature.Positional || parameter.Presence != callsignature.Required {
			return c.requireFunctionWrapper(span, name)
		}
		parameters[index] = parameter.Type
	}
	return types.FunctionOf(parameters, signature.returnType)
}
