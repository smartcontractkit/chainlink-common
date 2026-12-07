package query

import "github.com/smartcontractkit/chainlink-common/pkg/types/query/primitives"

// ApplyFieldRenames returns a copy of exprs with each Comparator's field name replaced according to renames
// (original name -> new name), recursing into boolean expressions. Names not present in renames are kept as-is.
func ApplyFieldRenames(exprs []Expression, renames map[string]string) []Expression {
	newExprs := make([]Expression, len(exprs))
	for i, expr := range exprs {
		if !expr.IsPrimitive() {
			newExprs[i] = Expression{
				BoolExpression: BoolExpression{
					Expressions:  ApplyFieldRenames(expr.BoolExpression.Expressions, renames),
					BoolOperator: expr.BoolExpression.BoolOperator,
				},
			}
			continue
		}
		comp, ok := expr.Primitive.(*primitives.Comparator)
		if !ok {
			newExprs[i] = expr
			continue
		}
		name := comp.Name
		if renamed, exists := renames[comp.Name]; exists {
			name = renamed
		}
		newExprs[i] = Comparator(name, comp.ValueComparators...)
	}
	return newExprs
}
