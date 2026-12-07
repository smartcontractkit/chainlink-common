package query

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-common/pkg/types/query/primitives"
)

func TestApplyFieldRenames(t *testing.T) {
	t.Parallel()

	renames := map[string]string{"old": "new"}
	exprs := []Expression{
		Comparator("old", primitives.ValueComparator{Value: 1, Operator: primitives.Eq}),
		Comparator("keep", primitives.ValueComparator{Value: 2, Operator: primitives.Gt}),
		Confidence(primitives.Finalized),
		Or(
			Comparator("old", primitives.ValueComparator{Value: 3, Operator: primitives.Lt}),
			Comparator("other", primitives.ValueComparator{Value: 4, Operator: primitives.Neq}),
		),
	}

	got := ApplyFieldRenames(exprs, renames)
	require.Len(t, got, len(exprs))

	assert.Equal(t, "new", got[0].Primitive.(*primitives.Comparator).Name)
	assert.Equal(t, "keep", got[1].Primitive.(*primitives.Comparator).Name)
	assert.Equal(t, exprs[2], got[2])

	require.False(t, got[3].IsPrimitive())
	assert.Equal(t, OR, got[3].BoolExpression.BoolOperator)
	assert.Equal(t, "new", got[3].BoolExpression.Expressions[0].Primitive.(*primitives.Comparator).Name)
	assert.Equal(t, "other", got[3].BoolExpression.Expressions[1].Primitive.(*primitives.Comparator).Name)

	// input is not mutated
	assert.Equal(t, "old", exprs[0].Primitive.(*primitives.Comparator).Name)
	assert.Equal(t, "old", exprs[3].BoolExpression.Expressions[0].Primitive.(*primitives.Comparator).Name)
}
