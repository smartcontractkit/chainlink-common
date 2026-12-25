package solana

import (
	"github.com/smartcontractkit/chainlink-common/pkg/types/chains/solana"
	"github.com/smartcontractkit/chainlink-common/pkg/types/query"
	"github.com/smartcontractkit/chainlink-common/pkg/types/query/primitives"
)

type Visitor interface {
	Address(primitive *Address)
	EventSig(primitive *EventSig)
	EventBySubkey(primitive *EventBySubkey)
	FilterName(primitive *FilterName)
}

type Address struct {
	PubKey solana.PublicKey
}

func (a *Address) Accept(visitor primitives.Visitor) {
	if v, ok := visitor.(Visitor); ok {
		v.Address(a)
	}
}

func NewAddressFilter(address solana.PublicKey) query.Expression {
	return query.Expression{
		Primitive: &Address{PubKey: address},
	}
}

type EventSig struct {
	Sig solana.EventSignature
}

func (e *EventSig) Accept(visitor primitives.Visitor) {
	if v, ok := visitor.(Visitor); ok {
		v.EventSig(e)
	}
}

func NewEventSigFilter(e solana.EventSignature) query.Expression {
	return query.Expression{
		Primitive: &EventSig{
			Sig: e,
		},
	}
}

type EventBySubkey struct {
	SubKeyIndex    uint64
	ValueComparers []IndexedValueComparator
}

type IndexedValueComparator struct {
	Value    solana.IndexedValue
	Operator primitives.ComparisonOperator
}

func (esk *EventBySubkey) Accept(visitor primitives.Visitor) {
	if v, ok := visitor.(Visitor); ok {
		v.EventBySubkey(esk)
	}
}

func NewEventBySubkeyFilter(subkeyIndex uint64, comparers []IndexedValueComparator) query.Expression {
	return query.Expression{
		Primitive: &EventBySubkey{
			SubKeyIndex:    subkeyIndex,
			ValueComparers: comparers,
		},
	}
}

// FilterName restricts results to logs indexed by the log poller filter registered under Name.
// Logs are stored once per tracking filter with subkey values parsed by that filter's IDL and subkey paths,
// so subkey comparisons are only meaningful against the filter that defined those paths.
type FilterName struct {
	Name string
}

func (f *FilterName) Accept(visitor primitives.Visitor) {
	if v, ok := visitor.(Visitor); ok {
		v.FilterName(f)
	}
}

func NewFilterNameFilter(name string) query.Expression {
	return query.Expression{
		Primitive: &FilterName{Name: name},
	}
}
