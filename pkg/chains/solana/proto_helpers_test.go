package solana_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	conv "github.com/smartcontractkit/chainlink-common/pkg/chains/solana"
	chain_common "github.com/smartcontractkit/chainlink-common/pkg/loop/chain-common"
	typesolana "github.com/smartcontractkit/chainlink-common/pkg/types/chains/solana"
	"github.com/smartcontractkit/chainlink-common/pkg/types/query"
	solprimitives "github.com/smartcontractkit/chainlink-common/pkg/types/query/primitives/solana"
)

func mkBytes(n int, fill byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = fill
	}
	return b
}

func TestPublicKeyConverters(t *testing.T) {
	t.Run("ConvertPublicKeyFromProto", func(t *testing.T) {
		cases := []struct {
			name            string
			in              []byte
			wantErrParts    []string
			wantEqualsInput bool
		}{
			{"accepts 32-byte public key", mkBytes(typesolana.PublicKeyLength, 0xAB), nil, true},
			{"rejects nil public key", nil, []string{"address can't be nil"}, false},
			{"rejects wrong length and shows base58", mkBytes(typesolana.PublicKeyLength-1, 0x01), []string{"invalid public key", "expected", "value="}, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := conv.ConvertPublicKeyFromProto(tc.in)
				if tc.wantErrParts != nil {
					require.Error(t, err, "expected error")
					for _, p := range tc.wantErrParts {
						require.Contains(t, err.Error(), p)
					}
					return
				}
				require.NoError(t, err)
				if tc.wantEqualsInput && !bytes.Equal(got[:], tc.in) {
					t.Fatalf("mismatch: got=%x want=%x", got[:], tc.in)
				}
			})
		}
	})

	t.Run("Roundtrip slice", func(t *testing.T) {
		keys := [][]byte{
			mkBytes(typesolana.PublicKeyLength, 0x11),
			mkBytes(typesolana.PublicKeyLength, 0x22),
		}
		dom, err := conv.ConvertPublicKeysFromProto(keys)
		require.NoError(t, err)
		require.Len(t, dom, 2)
		back := conv.ConvertPublicKeysToProto(dom)
		require.Len(t, back, 2)
		require.True(t, bytes.Equal(back[0], keys[0]) && bytes.Equal(back[1], keys[1]))
	})

	t.Run("AggregatesErrors", func(t *testing.T) {
		in := [][]byte{
			mkBytes(typesolana.PublicKeyLength, 0x01),
			mkBytes(typesolana.PublicKeyLength-1, 0x02),
			nil,
		}
		got, err := conv.ConvertPublicKeysFromProto(in)
		require.Nil(t, got)
		require.Error(t, err)
		msg := err.Error()
		require.Contains(t, msg, "public key[1]")
		require.Contains(t, msg, "public key[2]")
	})
}

func TestSignatureConverters(t *testing.T) {
	t.Run("ConvertSignatureFromProto", func(t *testing.T) {
		ok := mkBytes(typesolana.SignatureLength, 0xCD)
		got, err := conv.ConvertSignatureFromProto(ok)
		require.NoError(t, err)
		require.True(t, bytes.Equal(ok, got[:]))

		_, err = conv.ConvertSignatureFromProto(nil)
		require.ErrorContains(t, err, "signature can't be nil")

		_, err = conv.ConvertSignatureFromProto(mkBytes(typesolana.SignatureLength+1, 0x01))
		require.ErrorContains(t, err, "invalid signature")
		require.ErrorContains(t, err, "expected")
		require.ErrorContains(t, err, "value=")
	})

	t.Run("Batch/roundtrip", func(t *testing.T) {
		s1 := mkBytes(typesolana.SignatureLength, 0xAA)
		s2 := mkBytes(typesolana.SignatureLength, 0xBB)
		dom, err := conv.ConvertSignaturesFromProto([][]byte{s1, s2})
		require.NoError(t, err)
		back := conv.ConvertSignaturesToProto(dom)
		require.True(t, bytes.Equal(s1, back[0]) && bytes.Equal(s2, back[1]))
	})

	t.Run("AggregatesErrors", func(t *testing.T) {
		_, err := conv.ConvertSignaturesFromProto([][]byte{
			mkBytes(typesolana.SignatureLength-1, 0x01),
			nil,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "signature[0]")
		require.Contains(t, err.Error(), "signature[1]")
	})
}

func TestHashConverters(t *testing.T) {
	t.Run("ConvertHashFromProto", func(t *testing.T) {
		ok := mkBytes(typesolana.HashLength, 0xEF)
		got, err := conv.ConvertHashFromProto(ok)
		require.NoError(t, err)
		require.True(t, bytes.Equal(ok, got[:]))

		_, err = conv.ConvertHashFromProto(nil)
		require.ErrorContains(t, err, "hash can't be nil")

		_, err = conv.ConvertHashFromProto(mkBytes(typesolana.HashLength-2, 0x01))
		require.ErrorContains(t, err, "invalid hash")
		require.ErrorContains(t, err, "expected")
		require.ErrorContains(t, err, "value=") // base58 string
	})
}

func TestEventSignatureConverters(t *testing.T) {
	t.Run("ConvertEventSigFromProto", func(t *testing.T) {
		ok := mkBytes(typesolana.EventSignatureLength, 0xAA)
		got, err := conv.ConvertEventSigFromProto(ok)
		require.NoError(t, err)
		require.True(t, bytes.Equal(ok, got[:]))

		_, err = conv.ConvertEventSigFromProto(nil)
		require.ErrorContains(t, err, "hash can't be nil") // matches current message

		_, err = conv.ConvertEventSigFromProto(mkBytes(typesolana.EventSignatureLength-1, 0x01))
		require.ErrorContains(t, err, "invalid event signature")
	})
}

func TestValidateErrorValueIsBounded(t *testing.T) {
	oversized := mkBytes(64*1024, 0x01)
	assertBounded := func(t *testing.T, err error) {
		t.Helper()
		require.Error(t, err)
		require.Contains(t, err.Error(), "value=")
		require.Less(t, len(err.Error()), 512,
			"error length must not grow with a %d-byte wrong-length input", len(oversized))
	}

	t.Run("public key", func(t *testing.T) {
		_, err := conv.ConvertPublicKeyFromProto(oversized)
		assertBounded(t, err)
	})
	t.Run("signature", func(t *testing.T) {
		_, err := conv.ConvertSignatureFromProto(oversized)
		assertBounded(t, err)
	})
	t.Run("hash", func(t *testing.T) {
		_, err := conv.ConvertHashFromProto(oversized)
		assertBounded(t, err)
	})
}

func TestConvertExpressionsFromProto_Errors(t *testing.T) {
	testCases := []struct {
		Name          string
		In            []*conv.Expression
		ExpectedErr   string
		ExpectedFinal []query.Expression
	}{
		{
			Name: "empty",
		},
		{
			Name: "Empty evaluator",
			In:   []*conv.Expression{{}},
			ExpectedErr: "rpc error: code = InvalidArgument desc = err to convert expr idx 0 err: " +
				"unknown expression type: <nil>",
		},
		{
			Name: "Empty Expression_Primitive",
			In:   []*conv.Expression{{Evaluator: &conv.Expression_Primitive{}}},
			ExpectedErr: "rpc error: code = InvalidArgument desc = err to convert expr idx 0 err: " +
				"unknown primitive type: <nil>",
		},
		{
			Name: "Empty Expression_BooleanExpression",
			In:   []*conv.Expression{{Evaluator: &conv.Expression_BooleanExpression{}}},
			ExpectedFinal: []query.Expression{
				{BoolExpression: query.BoolExpression{}},
			},
		},
		{
			Name: "Nested empty Expression",
			In: []*conv.Expression{{
				Evaluator: &conv.Expression_BooleanExpression{
					BooleanExpression: &conv.BooleanExpression{
						Expression: []*conv.Expression{{}},
					},
				},
			}},
			ExpectedErr: "err to convert expr idx 0 err: failed to convert sub-expression 0: unknown expression type: <nil>",
		},
		{
			Name: "Empty Evaluator.Primitive.Primitive",
			In: []*conv.Expression{{
				Evaluator: &conv.Expression_Primitive{
					Primitive: &conv.Primitive{},
				},
			}},
			ExpectedErr: "rpc error: code = InvalidArgument desc = err to convert expr idx 0 err: unknown primitive type: <nil>",
		},
		{
			Name: "Empty Evaluator.Primitive.GeneralPrimitive",
			In: []*conv.Expression{{
				Evaluator: &conv.Expression_Primitive{
					Primitive: &conv.Primitive{
						Primitive: &conv.Primitive_GeneralPrimitive{},
					},
				},
			}},
			ExpectedErr: "rpc error: code = InvalidArgument desc = err to convert expr idx 0 err: rpc error: code = InvalidArgument desc = primitive can not be nil",
		},
		{
			Name: "Empty Evaluator.Primitive.GeneralPrimitive.Primitive",
			In: []*conv.Expression{{
				Evaluator: &conv.Expression_Primitive{
					Primitive: &conv.Primitive{
						Primitive: &conv.Primitive_GeneralPrimitive{
							GeneralPrimitive: &chain_common.Primitive{},
						},
					},
				},
			}},
			ExpectedErr: "rpc error: code = InvalidArgument desc = err to convert expr idx 0 err: rpc error: code = InvalidArgument desc = unknown primitive type: <nil>",
		},
		{
			Name: "Empty Comparator in GeneralPrimitive",
			In: []*conv.Expression{{
				Evaluator: &conv.Expression_Primitive{
					Primitive: &conv.Primitive{
						Primitive: &conv.Primitive_GeneralPrimitive{
							GeneralPrimitive: &chain_common.Primitive{
								Primitive: &chain_common.Primitive_Comparator{},
							},
						},
					},
				},
			}},
			ExpectedErr: "comparator can not be nil",
		},
		{
			Name: "Invalid Solana Address primitive (nil bytes)",
			In: []*conv.Expression{{
				Evaluator: &conv.Expression_Primitive{
					Primitive: &conv.Primitive{
						Primitive: &conv.Primitive_Address{Address: nil},
					},
				},
			}},
			ExpectedErr: "convert expr err: address can't be nil",
		},
		{
			Name: "Invalid Solana EventSig primitive (bad len)",
			In: []*conv.Expression{{
				Evaluator: &conv.Expression_Primitive{
					Primitive: &conv.Primitive{
						Primitive: &conv.Primitive_EventSig{EventSig: mkBytes(typesolana.EventSignatureLength-1, 0x01)},
					},
				},
			}},
			ExpectedErr: "failed to convert event sig: invalid event signature",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			got, err := conv.ConvertExpressionsFromProto(tc.In)
			if tc.ExpectedErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.ExpectedErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.ExpectedFinal, got)
		})
	}
}

func TestExpressions_Roundtrip_SolanaPrimitives(t *testing.T) {
	// Build (Address AND EventSig) OR EventBySubkey
	addrBytes := mkBytes(typesolana.PublicKeyLength, 0x01)
	evBytes := mkBytes(typesolana.EventSignatureLength, 0x02)

	addr, err := conv.ConvertPublicKeyFromProto(addrBytes)
	require.NoError(t, err)
	ev, err := conv.ConvertEventSigFromProto(evBytes)
	require.NoError(t, err)

	a := solprimitives.NewAddressFilter(addr)
	e := solprimitives.NewEventSigFilter(ev)
	evBy := solprimitives.NewEventBySubkeyFilter(1, []solprimitives.IndexedValueComparator{
		{Value: typesolana.IndexedValue{1, 2, 3}, Operator: 0},
	})

	expressions := []query.Expression{a, e, evBy}
	// to proto
	pb, err := conv.ConvertExpressionsToProto(expressions)
	require.NoError(t, err)
	require.Len(t, pb, 3)

	// from proto
	round, err := conv.ConvertExpressionsFromProto(pb)
	require.NoError(t, err)
	require.Len(t, round, 3)
	require.Equal(t, expressions, round)
}

func TestLPFilterAndSubkeysConverters(t *testing.T) {
	f := &conv.LPFilterQuery{
		Name:            "test",
		Address:         mkBytes(typesolana.PublicKeyLength, 0xAA),
		EventName:       "Evt",
		EventSig:        mkBytes(typesolana.EventSignatureLength, 0xBB),
		StartingBlock:   10,
		ContractIdlJson: []byte(`{"idl":1}`),
		SubkeyPaths:     []*conv.Subkeys{{Subkeys: []string{"a", "b"}}, {Subkeys: []string{"c"}}},
		Retention:       int64(time.Hour),
		MaxLogsKept:     100,
		IncludeReverted: true,
	}
	df, err := conv.ConvertLPFilterQueryFromProto(f)
	require.NoError(t, err)
	require.Equal(t, "test", df.Name)
	require.Len(t, df.SubkeyPaths, 2)

	back := conv.ConvertLPFilterQueryToProto(df)
	require.Equal(t, f.Name, back.Name)
	require.Equal(t, f.MaxLogsKept, back.MaxLogsKept)

	// Also exercise subkey helpers alone; ensure shape preserved.
	keys := [][]string{{"x", "y"}, {"z"}}
	ps := conv.ConvertSubkeyPathsToProto(keys)
	got := conv.ConvertSubkeyPathsFromProto(ps)
	require.Equal(t, keys, got)
}

func TestGettersAndSmallStructs_Smoke(t *testing.T) {
	// A few quick "does not panic / round-trips" on small structs

	// DataSlice
	ds := &conv.DataSlice{Offset: 5, Length: 7}
	dd := conv.ConvertDataSliceFromProto(ds)
	require.NotNil(t, dd)
	require.EqualValues(t, 5, *dd.Offset)
	require.EqualValues(t, 7, *dd.Length)
	ds2 := conv.ConvertDataSliceToProto(dd)
	require.EqualValues(t, 5, ds2.Offset)
	require.EqualValues(t, 7, ds2.Length)

	// UiTokenAmount
	ui := &conv.UiTokenAmount{Amount: "42", Decimals: 6, UiAmountString: "0.000042"}
	du := conv.ConvertUiTokenAmountFromProto(ui)
	require.NotNil(t, du)
	require.Equal(t, uint8(6), du.Decimals)
	ui2 := conv.ConvertUiTokenAmountToProto(du)
	require.EqualValues(t, 6, ui2.Decimals)

	// Commitment/Encoding enums (spot)
	require.Equal(t, conv.EncodingType_ENCODING_TYPE_BASE64, conv.ConvertEncodingTypeToProto(typesolana.EncodingBase64))
	require.Equal(t, typesolana.EncodingJSON, conv.ConvertEncodingTypeFromProto(conv.EncodingType_ENCODING_TYPE_JSON))
	require.Equal(t, conv.CommitmentType_COMMITMENT_TYPE_FINALIZED, conv.ConvertCommitmentToProto(typesolana.CommitmentFinalized))
	require.Equal(t, typesolana.CommitmentProcessed, conv.ConvertCommitmentFromProto(conv.CommitmentType_COMMITMENT_TYPE_PROCESSED))
}

func TestGetSignatureStatusesConverters(t *testing.T) {
	req := &conv.GetSignatureStatusesRequest{Sigs: [][]byte{mkBytes(typesolana.SignatureLength, 0xAA)}}
	dr, err := conv.ConvertGetSignatureStatusesRequestFromProto(req)
	require.NoError(t, err)
	req2 := conv.ConvertGetSignatureStatusesRequestToProto(dr)
	require.Len(t, req2.Sigs, 1)
	require.True(t, bytes.Equal(req.Sigs[0], req2.Sigs[0]))
	c := uint64(2)
	rep := &conv.GetSignatureStatusesReply{
		Results: []*conv.GetSignatureStatusesResult{{
			Slot:               1,
			Confirmations:      &c,
			Err:                "",
			ConfirmationStatus: conv.ConfirmationStatusType_CONFIRMATION_STATUS_TYPE_CONFIRMED,
		}},
	}
	drep := conv.ConvertGetSignatureStatusesReplyFromProto(rep)
	require.EqualValues(t, 1, drep.Results[0].Slot)
	require.NotNil(t, drep.Results[0].Confirmations)
	require.Equal(t, c, *drep.Results[0].Confirmations)

	rep2 := conv.ConvertGetSignatureStatusesReplyToProto(drep)
	require.Equal(t, &c, rep2.Results[0].Confirmations)
	require.Equal(t, conv.ConfirmationStatusType_CONFIRMATION_STATUS_TYPE_CONFIRMED, rep2.Results[0].ConfirmationStatus)
}

func TestExternalRequestProtoRoundTrip(t *testing.T) {
	t.Run("GetAccountInfoRequest", func(t *testing.T) {
		pk := typesolana.PublicKey{}
		copy(pk[:], mkBytes(typesolana.PublicKeyLength, 0xAB))
		d := typesolana.GetAccountInfoRequest{
			Account: pk,
			Opts: &typesolana.GetAccountInfoOpts{
				Encoding:   typesolana.EncodingBase64,
				Commitment: typesolana.CommitmentFinalized,
			},
			IsExternal: true,
		}
		pb := conv.ConvertGetAccountInfoRequestToProto(d)
		got, err := conv.ConvertGetAccountInfoRequestFromProto(pb)
		require.NoError(t, err)
		require.Equal(t, d, got)
	})

	t.Run("GetMultipleAccountsRequest", func(t *testing.T) {
		d := &typesolana.GetMultipleAccountsRequest{
			Accounts: []typesolana.PublicKey{
				{1},
				func() (pk typesolana.PublicKey) { copy(pk[:], mkBytes(typesolana.PublicKeyLength, 0xCD)); return pk }(),
			},
			Opts: &typesolana.GetMultipleAccountsOpts{
				Encoding:   typesolana.EncodingJSONParsed,
				Commitment: typesolana.CommitmentProcessed,
			},
			IsExternal: true,
		}
		pb := conv.ConvertGetMultipleAccountsRequestToProto(d)
		got := conv.ConvertGetMultipleAccountsRequestFromProto(pb)
		require.Equal(t, d.Accounts[0], got.Accounts[0])
		require.Equal(t, d.Accounts[1], got.Accounts[1])
		require.Equal(t, d.IsExternal, got.IsExternal)
		require.Equal(t, d.Opts, got.Opts)
	})

	t.Run("GetProgramAccountsRequest", func(t *testing.T) {
		program := typesolana.PublicKey{}
		copy(program[:], mkBytes(typesolana.PublicKeyLength, 0x42))
		d := typesolana.GetProgramAccountsRequest{
			Program: program,
			Opts: &typesolana.GetProgramAccountsOpts{
				Encoding:   typesolana.EncodingBase64,
				Commitment: typesolana.CommitmentFinalized,
				Filters: []typesolana.RPCFilter{
					{DataSize: 165},
					{
						Memcmp: &typesolana.RPCFilterMemcmp{
							Offset: 0,
							Bytes:  []byte{1, 2, 3},
						},
					},
				},
			},
			IsExternal: true,
		}
		pb, err := conv.ConvertGetProgramAccountsRequestToProto(d)
		require.NoError(t, err)
		got, err := conv.ConvertGetProgramAccountsRequestFromProto(pb)
		require.NoError(t, err)
		require.Equal(t, d, got)
	})

	t.Run("GetProgramAccountsRequest nil opts roundtrip", func(t *testing.T) {
		program := typesolana.PublicKey{}
		copy(program[:], mkBytes(typesolana.PublicKeyLength, 0x42))
		d := typesolana.GetProgramAccountsRequest{Program: program}
		pb, err := conv.ConvertGetProgramAccountsRequestToProto(d)
		require.NoError(t, err)
		got, err := conv.ConvertGetProgramAccountsRequestFromProto(pb)
		require.NoError(t, err)
		require.Equal(t, d.Program, got.Program)
		require.Nil(t, got.Opts)
	})

	t.Run("GetTransactionRequest", func(t *testing.T) {
		var sig typesolana.Signature
		copy(sig[:], mkBytes(typesolana.SignatureLength, 0xEF))
		d := typesolana.GetTransactionRequest{Signature: sig, IsExternal: true}
		pb := conv.ConvertGetTransactionRequestToProto(d)
		got, err := conv.ConvertGetTransactionRequestFromProto(pb)
		require.NoError(t, err)
		require.Equal(t, d, got)
	})

	t.Run("SimulateTXRequest", func(t *testing.T) {
		var recv typesolana.PublicKey
		copy(recv[:], mkBytes(typesolana.PublicKeyLength, 0x11))
		d := typesolana.SimulateTXRequest{
			Receiver:           recv,
			EncodedTransaction: "txdata",
			Opts: &typesolana.SimulateTXOpts{
				SigVerify:  true,
				Commitment: typesolana.CommitmentConfirmed,
			},
			IsExternal: true,
		}
		pb := conv.ConvertSimulateTXRequestToProto(d)
		got, err := conv.ConvertSimulateTXRequestFromProto(pb)
		require.NoError(t, err)
		require.Equal(t, d, got)
	})
}

func TestGetProgramAccountsProtoConvertersNil(t *testing.T) {
	t.Run("ConvertGetProgramAccountsRequestFromProto nil request", func(t *testing.T) {
		got, err := conv.ConvertGetProgramAccountsRequestFromProto(nil)
		require.Error(t, err)
		require.Contains(t, err.Error(), "nil GetProgramAccountsRequest")
		require.Equal(t, typesolana.GetProgramAccountsRequest{}, got)
	})

	t.Run("ConvertGetProgramAccountsRequestFromProto nil program", func(t *testing.T) {
		got, err := conv.ConvertGetProgramAccountsRequestFromProto(&conv.GetProgramAccountsRequest{})
		require.Error(t, err)
		require.Contains(t, err.Error(), "address can't be nil")
		require.Equal(t, typesolana.GetProgramAccountsRequest{}, got)
	})

	t.Run("ConvertGetProgramAccountsOptsFromProto nil", func(t *testing.T) {
		require.Nil(t, conv.ConvertGetProgramAccountsOptsFromProto(nil))
	})

	t.Run("ConvertGetProgramAccountsOptsToProto nil", func(t *testing.T) {
		got, err := conv.ConvertGetProgramAccountsOptsToProto(nil)
		require.NoError(t, err)
		require.Nil(t, got)
	})

	t.Run("ConvertGetProgramAccountsReplyFromProto nil", func(t *testing.T) {
		got, err := conv.ConvertGetProgramAccountsReplyFromProto(nil)
		require.NoError(t, err)
		require.Nil(t, got)
	})

	t.Run("ConvertGetProgramAccountsReplyToProto nil", func(t *testing.T) {
		require.Nil(t, conv.ConvertGetProgramAccountsReplyToProto(nil))
	})

	t.Run("ConvertGetProgramAccountsReplyFromProto nil keyed account entry", func(t *testing.T) {
		got, err := conv.ConvertGetProgramAccountsReplyFromProto(&conv.GetProgramAccountsReply{
			Value: []*conv.KeyedAccount{nil},
		})
		require.NoError(t, err)
		require.Len(t, got.Value, 1)
		require.Nil(t, got.Value[0])
	})

	t.Run("ConvertKeyedAccountFromProto nil", func(t *testing.T) {
		got, err := conv.ConvertKeyedAccountFromProto(nil)
		require.NoError(t, err)
		require.Nil(t, got)
	})

	t.Run("ConvertKeyedAccountFromProto nil pubkey", func(t *testing.T) {
		got, err := conv.ConvertKeyedAccountFromProto(&conv.KeyedAccount{Account: &conv.Account{}})
		require.Error(t, err)
		require.Nil(t, got)
		require.Contains(t, err.Error(), "address can't be nil")
	})

	t.Run("ConvertKeyedAccountToProto nil", func(t *testing.T) {
		require.Nil(t, conv.ConvertKeyedAccountToProto(nil))
	})

	t.Run("ConvertRPCFilterMemcmpFromProto nil", func(t *testing.T) {
		require.Nil(t, conv.ConvertRPCFilterMemcmpFromProto(nil))
	})

	t.Run("ConvertRPCFilterMemcmpToProto nil", func(t *testing.T) {
		require.Nil(t, conv.ConvertRPCFilterMemcmpToProto(nil))
	})

	t.Run("ConvertRPCFilterFromProto nil", func(t *testing.T) {
		require.Equal(t, typesolana.RPCFilter{}, conv.ConvertRPCFilterFromProto(nil))
	})

	t.Run("ConvertRPCFilterToProto empty", func(t *testing.T) {
		got, err := conv.ConvertRPCFilterToProto(typesolana.RPCFilter{})
		require.Error(t, err)
		require.Nil(t, got)
		require.Contains(t, err.Error(), "empty RPC filter")
	})

	t.Run("ConvertRPCFiltersFromProto nil and empty", func(t *testing.T) {
		require.Nil(t, conv.ConvertRPCFiltersFromProto(nil))
		require.Nil(t, conv.ConvertRPCFiltersFromProto([]*conv.RPCFilter{}))
	})

	t.Run("ConvertRPCFiltersToProto nil and empty", func(t *testing.T) {
		got, err := conv.ConvertRPCFiltersToProto(nil)
		require.NoError(t, err)
		require.Nil(t, got)
		got, err = conv.ConvertRPCFiltersToProto([]typesolana.RPCFilter{})
		require.NoError(t, err)
		require.Nil(t, got)
	})

	t.Run("ConvertRPCFiltersFromProto skips nil filter entries", func(t *testing.T) {
		got := conv.ConvertRPCFiltersFromProto([]*conv.RPCFilter{nil, {DataSize: 8}})
		require.Len(t, got, 2)
		require.Equal(t, typesolana.RPCFilter{}, got[0])
		require.Equal(t, uint64(8), got[1].DataSize)
	})

	t.Run("ConvertRPCFiltersToProto rejects empty filter", func(t *testing.T) {
		got, err := conv.ConvertRPCFiltersToProto([]typesolana.RPCFilter{{}, {DataSize: 42}})
		require.Error(t, err)
		require.Nil(t, got)
		require.Contains(t, err.Error(), "filter[0]")
		require.Contains(t, err.Error(), "empty RPC filter")
	})

	t.Run("ConvertRPCFiltersToProto valid filters", func(t *testing.T) {
		got, err := conv.ConvertRPCFiltersToProto([]typesolana.RPCFilter{{DataSize: 42}})
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, uint64(42), got[0].DataSize)
	})
}

func TestErrorJoinBehavior_PublicKeys(t *testing.T) {
	in := [][]byte{
		mkBytes(typesolana.PublicKeyLength-1, 0x01),
		nil,
	}
	_, err := conv.ConvertPublicKeysFromProto(in)
	require.Error(t, err)
	// Error should mention both indices
	require.Contains(t, err.Error(), "public key[0]")
	require.Contains(t, err.Error(), "public key[1]")

	// Ensure errors.Is behaves reasonably (not super strict here)
	require.ErrorIs(t, err, err)
}

func TestConvertCPIFilterConfigToProto(t *testing.T) {
	t.Run("nil input returns nil", func(t *testing.T) {
		got, err := conv.ConvertCPIFilterConfigToProto(nil)
		require.NoError(t, err)
		require.Nil(t, got)
	})

	t.Run("valid config converts successfully", func(t *testing.T) {
		addr := mkBytes(typesolana.PublicKeyLength, 0xAB)
		methodName := []byte("someMethod")
		in := &conv.CPIFilterConfig{
			DestAddress: addr,
			MethodName:  methodName,
		}
		got, err := conv.ConvertCPIFilterConfigToProto(in)
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Equal(t, addr, got.DestAddress[:])
		require.Equal(t, "someMethod", got.MethodName)
	})

	t.Run("nil address returns error", func(t *testing.T) {
		in := &conv.CPIFilterConfig{
			DestAddress: nil,
			MethodName:  []byte("method"),
		}
		got, err := conv.ConvertCPIFilterConfigToProto(in)
		require.Error(t, err)
		require.Nil(t, got)
		require.Contains(t, err.Error(), "convert address err")
		require.Contains(t, err.Error(), "address can't be nil")
	})

	t.Run("invalid address length returns error", func(t *testing.T) {
		in := &conv.CPIFilterConfig{
			DestAddress: mkBytes(typesolana.PublicKeyLength-1, 0x01),
			MethodName:  []byte("method"),
		}
		got, err := conv.ConvertCPIFilterConfigToProto(in)
		require.Error(t, err)
		require.Nil(t, got)
		require.Contains(t, err.Error(), "convert address err")
		require.Contains(t, err.Error(), "invalid public key")
	})

	t.Run("empty method name is allowed", func(t *testing.T) {
		addr := mkBytes(typesolana.PublicKeyLength, 0x11)
		in := &conv.CPIFilterConfig{
			DestAddress: addr,
			MethodName:  nil,
		}
		got, err := conv.ConvertCPIFilterConfigToProto(in)
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Empty(t, got.MethodName)
	})
}

func TestTransactionConfigConverters(t *testing.T) {
	t.Run("nil proto is zero value", func(t *testing.T) {
		got := conv.ConvertTransactionConfigFromProto(nil)
		require.Equal(t, typesolana.TransactionConfig{}, got)
		require.Nil(t, conv.ConvertTransactionConfigToProto(got))
	})

	t.Run("roundtrip", func(t *testing.T) {
		limit := uint32(150_000)
		fee := uint64(42)
		dataSize := uint32(64 * 1024 * 1024)
		heap := uint32(32 * 1024)
		in := typesolana.TransactionConfig{
			PriorityFee:                 &fee,
			ComputeUnitLimit:            &limit,
			LoadedAccountsDataSizeLimit: &dataSize,
			HeapSize:                    &heap,
		}
		p := conv.ConvertTransactionConfigToProto(in)
		require.NotNil(t, p)
		got := conv.ConvertTransactionConfigFromProto(p)
		require.Equal(t, in, got)
	})
}

func TestParsedMessageTransactionConfigRoundtrip(t *testing.T) {
	limit := uint32(200_000)
	msg := typesolana.Message{
		AccountKeys:     []typesolana.PublicKey{typesolana.PublicKey(mkBytes(typesolana.PublicKeyLength, 0x11))},
		RecentBlockhash: typesolana.Hash(mkBytes(typesolana.HashLength, 0x22)),
		TransactionConfig: typesolana.TransactionConfig{
			ComputeUnitLimit: &limit,
		},
	}
	p := conv.ConvertParsedMessageToProto(msg)
	require.NotNil(t, p.TransactionConfig)
	require.Equal(t, limit, p.TransactionConfig.GetComputeUnitLimit())

	got, err := conv.ConvertParsedMessageFromProto(p)
	require.NoError(t, err)
	require.NotNil(t, got.TransactionConfig.ComputeUnitLimit)
	require.Equal(t, limit, *got.TransactionConfig.ComputeUnitLimit)
}
