// Package cresettings contains configurable settings definitions for nodes in the CRE.
// Environment Variables:
//   - CL_CRE_SETTINGS_DEFAULT: defaults like in ./defaults.json - initializes Default
//   - CL_CRE_SETTINGS: scoped settings like in ../settings/testdata/config.json - initializes DefaultGetter
package cresettings

import (
	"encoding/json"
	"log"
	"os"
	"time"

	"golang.org/x/time/rate"

	"github.com/smartcontractkit/chainlink-common/pkg/config"
	. "github.com/smartcontractkit/chainlink-common/pkg/settings"
)

const (
	EnvNameSettings        = "CL_CRE_SETTINGS"
	EnvNameSettingsDefault = "CL_CRE_SETTINGS_DEFAULT"
)

func init() { reinit() }
func reinit() {
	if v, ok := os.LookupEnv(EnvNameSettingsDefault); ok {
		err := json.Unmarshal([]byte(v), &Default)
		if err != nil {
			log.Fatalf("failed to initialize defaults: %v", err)
		}
	}
	err := InitConfig(&Default)
	if err != nil {
		log.Fatalf("failed to initialize keys: %v", err)
	}
	Config = Default

	if v, ok := os.LookupEnv(EnvNameSettings); ok {
		DefaultGetter, err = NewJSONGetter([]byte(v))
		if err != nil {
			log.Fatalf("failed to initialize settings: %v", err)
		}
	} else {
		DefaultGetter = nil
	}
}

// DefaultGetter is a default settings getter populated from the env var CL_CRE_SETTINGS if set, otherwise it is nil.
var DefaultGetter Getter

// Deprecated: use Default
var Config Schema

var (
	year2100                 = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
	year2101                 = time.Date(2101, 1, 1, 0, 0, 0, 0, time.UTC)
	disabledFeatureTimeRange = TimeRange(year2100, year2101)
)

var Default = Schema{
	WorkflowLimit:                     Int(1000),
	WorkflowExecutionConcurrencyLimit: Int(1000),
	GatewayIncomingPayloadSizeLimit:   Size(1 * config.MByte),
	GatewayVaultManagementEnabled:     Bool(true),
	// Deprecated: feature flag has been retired; behavior is now always enabled.
	VaultJWTAuthEnabled:                         Bool(false),
	CentralizedWorkflowOwnerVerificationEnabled: Bool(false),
	RemoteExecutableWorkflowDONBindingEnabled:   Bool(false),
	CoordinatedEngineEnabled:                    Bool(false), // Deprecated: use PerWorkflow.CoordinatedEngineEnabled.
	ShardingFailoverEnabled:                     Bool(false),
	TimeoutBasedFailover:                        Bool(false),
	TimeoutBasedFailoverWindow:                  Duration(5 * time.Minute),
	ShardOwnershipCheckTimeout:                  Duration(15 * time.Second),
	TenantID:                                    Uint64(0),
	// Deprecated: retained for backwards compatibility; workflow owner identifies secret ownership.
	VaultOrgIdAsSecretOwnerEnabled:  Bool(false),
	PropagateOrgIDInRequestMetadata: Bool(false),
	VaultBase64EncodingEnabled:      Bool(false),
	VaultForceEmptyOCRRounds:        Bool(false),
	// Deprecated: feature flag has been retired; behavior is now always enabled.
	VaultOptimizationsEnabled: Bool(false),
	// Deprecated: feature flag has been retired; behavior is now always enabled.
	VaultGetSecretsShareAggregationIncludesPublicKeys: Bool(false),
	VaultOwnerAddressCanonicalizationEnabled:          Bool(false),
	// Deprecated: feature flag has been retired; behavior is now always enabled.
	VaultJSONOmitUnpopulatedEnabled: Bool(false),
	// Deprecated: feature flag has been retired; behavior is now always enabled.
	VaultGetSecretsRelaxedConsensusEnabled: Bool(false),
	// Deprecated: feature flag has been retired; behavior is now always enabled.
	VaultIncludeInvalidPendingItemsEnabled: Bool(false),
	VaultPendingQueueStallThreshold:        Int(0),
	// Deprecated: feature flag has been retired; behavior is now always enabled.
	VaultSignedResponseRequestIDEnabled:              Bool(false),
	VaultZoneBWorkflowGetSecretsRestrictEnabled:      Bool(false),
	VaultGetSecretsIncludePublicKeyEnabled:           Bool(false),
	VaultPublicKeyEncryptOnlyEnabled:                 Bool(false),
	GatewayHTTPGlobalRate:                            Rate(rate.Limit(500), 500),
	GatewayHTTPPerNodeRate:                           Rate(rate.Limit(100), 100),
	GatewayConfidentialRelayGlobalRate:               Rate(rate.Limit(50), 10),
	GatewayConfidentialRelayPerNodeRate:              Rate(rate.Limit(10), 10),
	GatewayHTTPActionMtlsRequestRate:                 Rate(rate.Every(30*time.Second), 0),
	GatewayHTTPActionMtlsConcurrencyLimit:            Int(50),
	GatewayHTTPActionOutboundConcurrencyLimit:        Int(875),
	GatewayHTTPActionOutboundPerNodeConcurrencyLimit: Int(175),
	GatewayHTTPActionResponseSizeLimit:               Size(5 * config.MByte),
	GatewayHTTPActionCacheSizeLimit:                  Size(256 * config.MByte),
	GatewayHTTPActionCacheEntrySizeLimit:             Size(7 * config.MByte),
	GatewayHTTPActionCacheEntryLimit:                 Int(100_000),
	DispatcherGlobalRate:                             Rate(rate.Limit(5000), 5000),
	DispatcherPerSenderRate:                          Rate(rate.Limit(500), 1000),
	CentralTriggerEventQueueLimit:                    Int(1000),
	CentralTriggerQueueDrainInterval:                 Duration(500 * time.Millisecond),
	ConsensusQueueExpirationGraceInterval:            Duration(time.Minute), // 1/10th of PerWorkflow.TriggerEventQueueTimeout
	FeatureConsensusQueueKVDrainActivePeriod:         disabledFeatureTimeRange,
	TriggerRegistrationStatusUpdateTimeout:           Duration(0 * time.Second),
	BaseTriggerRetryInterval:                         Duration(30 * time.Second),
	BaseTriggerMaxRetries:                            Int(20),
	BaseTriggerPruneAge:                              Duration(24 * time.Hour),
	BaseTriggerMaxSendsPerTick:                       Int(20),
	WASMPollOneoffSubscriptionLimit:                  Int(128),
	WorkflowRegistryMaxResultsPerQuery:               Int(300),

	// DANGER(cedric): Be extremely careful changing these vault limits below as they act as a default value
	// used by the Vault OCR plugin -- changing these values could cause issues with the plugin during an image
	// upgrade as nodes apply the old and new values inconsistently. A safe upgrade path
	// must ensure that we are overriding the default in the onchain configuration for the contract.

	// Deprecated: Use global.PerOwner.VaultCiphertextSizeLimit (global) or owner.<addr>.PerOwner.VaultCiphertextSizeLimit (per owner) instead.
	VaultCiphertextSizeLimit:          Size(2 * config.KByte),
	VaultIdentifierKeySizeLimit:       Size(64 * config.Byte),
	VaultIdentifierOwnerSizeLimit:     Size(64 * config.Byte),
	VaultIdentifierNamespaceSizeLimit: Size(64 * config.Byte),
	VaultPluginBatchSizeLimit:         Int(10),
	VaultRequestBatchSizeLimit:        Int(10),
	VaultPendingQueueWriteSizeLimit:   Int(1000),
	VaultShareSizeLimit:               Size(600 * config.Byte),

	VaultMaxQuerySizeLimit:       Size(102400 * config.Byte),
	VaultMaxObservationSizeLimit: Size(512 * config.KByte),
	// Back of the envelope calculation:
	// - An item can contain 2KB of ciphertext, 192 bytes of metadata (key, owner, namespace),
	// a UUID (16 bytes) plus some overhead = ~2.5KB per item
	// There can be 10 such items in a request, and 20 per batch, so 2.5KB * 10 * 20 = 500KB
	// However as a buffer for reports, which have additional data, setting the next 2 fields to 2 mb.
	VaultMaxReportsPlusPrecursorSizeLimit: Size(2 * config.MByte),
	VaultMaxReportSizeLimit:               Size(2 * config.MByte),
	VaultMaxReportCount:                   Int(10),
	// assumption for largest item:
	// create request with the maximum ciphertext length:
	// - 192 bytes (sum of MaxIdentifierKeyLengthBytes + MaxIdentifierOwnerLengthBytes + MaxIdentifierNamespaceLengthBytes)
	// - 2048 bytes (MaxCiphertextLengthBytes)
	// = ~2240 bytes for an item
	// There are 10 items per request (separate vault setting), 10 request per batch (BatchSize)
	// i.e. ~224 KB per batch
	// For a batch we will write:
	// - a secret + metadata record per item
	//   - the secrets are 224 KB total
	//   - the metadata is a list of secret identifiers,
	//     there are a maximum of 100 secrets per owner (MaxSecretsPerOwner)
	//     i.e. 192 bytes * 100 = ~19.2 KB
	// - the pending queue
	//   - 10 requests in the pending queue, each request is ~22.4Kb = ~22.4 KB
	//   - an index record =  8bytes
	// - total = ~224 KB + ~19.2 KB + ~224 KB + 8 bytes = ~467.2 KB
	// Setting to 1.4MB to allow for some buffer.
	VaultMaxKeyValueModifiedKeysPlusValuesSizeLimit: Size(1468006 * config.Byte),
	// 10 batch size * 10 items per batch * 2 records modified per item (secret + metadata record)
	// plus 10 batchsize items in the pending queue + 1 index record
	// = 211 total.
	// plus some buffer.
	VaultMaxKeyValueModifiedKeys: Int(300),
	// Assuming a request is max 25KB, we add a bit of buffer to allow some room.
	VaultMaxBlobPayloadSizeLimit: Size(25600 * config.Byte),
	// Per docs, this should allow some additional buffer to allow for reaping time.
	VaultMaxPerOracleUnexpiredBlobCumulativePayloadSizeLimit: Size(31457280 * config.Byte),
	VaultMaxPerOracleUnexpiredBlobCount:                      Int(1000),

	// MissingRequestRecoveryEnabled
	MissingRequestRecoveryEnabled: Bool(false),

	DonTimeSequencedTimestampsActivePeriod: disabledFeatureTimeRange,
	CRONV2ActivePeriod:                     disabledFeatureTimeRange,
	ConsensusV2ActivePeriod:                disabledFeatureTimeRange,

	// Confidential Compute (San Marino framework) node-level settings. Defaults
	// mirror the previous hardcoded executor defaults so behavior is unchanged
	// until explicitly overridden.
	ConfidentialCompute: confidentialCompute{
		GlobalRate:                      Rate(rate.Limit(1000), 1000),
		MaxRetries:                      Int(3),
		RetryBackoff:                    Duration(2 * time.Second),
		SecretsCacheEnabled:             Bool(false),
		EnclaveRequestTimeout:           Duration(30 * time.Second),
		PublicKeyRequestTimeout:         Duration(5 * time.Second),
		ConfidentialRelayHandlerTimeout: Duration(60 * time.Second),
		ConfidentialHTTPVaultGetSecretsDirectlyActivePeriod: disabledFeatureTimeRange,
		RelayResponseCache: ccRelayResponseCache{
			TTL:             Duration(10 * time.Minute),
			CleanupInterval: Duration(1 * time.Minute),
		},
		InsecureSkipTLSVerify:   Bool(false),
		EnclaveRefreshInterval:  Duration(10 * time.Second),
		PublicKeyRetriesMax:     Int(2),
		PublicKeyRetriesBackoff: Duration(5 * time.Second),
		PublicKeyCache:          defaultCCPublicKeyCache,
		Session:                 defaultCCSession,
		// Per-capability overrides. Each capability resolves its own group first
		// and falls back to the shared field above when the key is unset, so
		// tuning one capability never moves the other while existing shared
		// overrides keep applying.
		HTTP:      defaultConfidentialComputePerCapability,
		Workflows: defaultConfidentialComputePerCapability,
	},

	PerOrg: Orgs{
		BaseTriggerRetransmitEnabled:      Bool(false),
		WorkflowExecutionConcurrencyLimit: Int(100),
		ZeroBalancePruningTimeout:         Duration(24 * time.Hour),
		BillingFaultDropRate:              Float64(0),
		BillingFaultPerturbRate:           Float64(0),
		BillingFaultPerturbDelta:          Int64(0),
		BillingFaultNodeRate:              Float64(1),
		HTTPAction: perOrgHTTPAction{
			MtlsRateLimit: Rate(rate.Every(30*time.Second), 3),
		},
	},
	PerOwner: Owners{
		WorkflowLimit:                     Int(1000),
		WorkflowExecutionConcurrencyLimit: Int(5),

		// DANGER(cedric): Be extremely careful changing these vault limits below as they act as a default value
		// used by the Vault OCR plugin -- changing these values could cause issues with the plugin during an image
		// upgrade as nodes apply the old and new values inconsistently. A safe upgrade path
		// must ensure that we are overriding the default in the onchain configuration for the contract.
		VaultCiphertextSizeLimit: Size(2 * config.KByte),
		VaultSecretsLimit:        Int(100),

		// Default deny: no zone-b workflow owner may read vault secrets unless
		// explicitly allowlisted via owner.<addr>.PerOwner.VaultZoneBGetSecretsAllowed.
		VaultZoneBGetSecretsAllowed: Bool(false),

		// Confidential Compute per-workflow-owner request rate. Mirrors the
		// previous hardcoded WorkflowOwner RPS/burst executor defaults.
		ConfidentialCompute: ownerConfidentialCompute{
			Rate:      Rate(rate.Limit(1000), 1000),
			HTTP:      defaultOwnerConfidentialComputePerCapability,
			Workflows: defaultOwnerConfidentialComputePerCapability,
		},
	},
	PerWorkflow: Workflows{
		TriggerRegistrationsTimeout:    Duration(10 * time.Second),
		TriggerEventQueueLimit:         Int(50),
		TriggerEventQueueTimeout:       Duration(10 * time.Minute),
		TriggerSubscriptionTimeout:     Duration(15 * time.Second),
		TriggerSubscriptionLimit:       Int(10),
		CapabilityConcurrencyLimit:     Int(30), // we should rely on per-capability execution limits instead of concurrency limit
		CapabilityCallTimeout:          Duration(3 * time.Minute),
		SecretsConcurrencyLimit:        Int(5),
		CapabilityAwaitBatchLimit:      Int(100),
		SecretsAwaitBatchLimit:         Int(10), // each awaited GetSecretsRequest is already a batch request
		ExecutionConcurrencyLimit:      Int(5),
		ExecutionTimeout:               Duration(5 * time.Minute),
		ExecutionResponseLimit:         Size(100 * config.KByte),
		ExecutionResponseLimitEnforced: Bool(false),
		ExecutionTimestampsEnabled:     Bool(false),
		CoordinatedEngineEnabled:       Bool(false),
		WASMMemoryLimit:                Size(100 * config.MByte),
		WASMTableElementsLimit:         Int(1_000_000),
		WASMBinarySizeLimit:            Size(100 * config.MByte),
		WASMCompressedBinarySizeLimit:  Size(20 * config.MByte),
		WASMConfigSizeLimit:            Size(50 * config.KByte),
		WASMSecretsSizeLimit:           Size(27 * config.KByte),
		LogLineLimit:                   Size(config.KByte),
		LogEventLimit:                  Int(1_000),
		UserMetricEnabled:              Bool(false),
		UserMetricPayloadLimit:         Size(4 * config.KByte),
		UserMetricNameLengthLimit:      Int(128),
		UserMetricLabelsPerMetric:      Int(20),
		UserMetricLabelValueLength:     Int(256),
		ChainAllowed: PerChainSelector(Bool(false), map[string]bool{
			// geth-devnet2
			"12922642891491394802": true,
			// geth-testnet
			"3379446385462418246": true,
			// solana-testnet
			"12463857294658392847": true,
		}),

		CRONTrigger: cronTrigger{
			FastestScheduleInterval: Duration(30 * time.Second),
		},
		HTTPTrigger: httpTrigger{
			RateLimit: Rate(rate.Every(30*time.Second), 3),
		},
		LogTrigger: logTrigger{
			EventRateLimit:           Rate(rate.Every(time.Minute/10), 10),
			FilterAddressLimit:       Int(5),
			FilterTopicsPerSlotLimit: Int(10),
			EventSizeLimit:           Size(5 * config.KByte),
		},

		ChainWrite: chainWrite{
			TargetsLimit:    Int(10),
			ReportSizeLimit: Size(5 * config.KByte),
			EVM: evmChainWrite{
				TransactionGasLimit: Uint64(5_000_000),
				GasLimit: PerChainSelector(Uint64(5_000_000), map[string]uint64{
					// geth-testnet
					"3379446385462418246": 10_000_000,
					// geth-devnet2
					"12922642891491394802": 50_000_000,
				}),
				ReportSizeLimit: Size(5 * config.KByte),
			},
			Solana: solanaChainWrite{
				ReportSizeLimit: Size(265 * config.Byte),
				GasLimit:        PerChainSelector(Uint32(300_000), map[string]uint32{}),
			},
			Aptos: aptosChainWrite{
				ReportSizeLimit: Size(5 * config.KByte),
				GasLimit:        PerChainSelector(Uint64(2_000_000), map[string]uint64{}),
			},
			Stellar: stellarChainWrite{
				ReportSizeLimit: Size(5 * config.KByte),
				MaxResourceFee:  PerChainSelector(Uint64(1_000_000), map[string]uint64{}),
			},
		},
		ChainRead: chainRead{
			CallLimit:          Int(15),
			LogQueryBlockLimit: Uint64(100),
			PayloadSizeLimit:   Size(5 * config.KByte),
			Solana: solanaChainRead{
				BatchItemLimit:   Int(100),
				PayloadSizeLimit: Size(5 * config.KByte),
			},
		},
		Consensus: consensus{
			ObservationSizeLimit: Size(100 * config.KByte),
			CallLimit:            Int(20),
		},
		HTTPAction: httpAction{
			CallLimit:         Int(5),
			CacheAgeLimit:     Duration(10 * time.Minute),
			ConnectionTimeout: Duration(10 * time.Second),
			RequestSizeLimit:  Size(10 * config.KByte),
			ResponseSizeLimit: Size(100 * config.KByte),
			GatewayProxyDonID: String(""),
		},
		ConfidentialHTTP: confidentialHTTP{
			CallLimit:         Int(5),
			ConnectionTimeout: Duration(10 * time.Second),
			RequestSizeLimit:  Size(10 * config.KByte),
			ResponseSizeLimit: Size(100 * config.KByte),
		},
		ConfidentialWorkflows: confidentialWorkflows{
			Enabled: Bool(false),
		},
		Secrets: secrets{
			CallLimit: Int(5),
		},
		DONTime: donTime{
			RequestTimeout: Duration(30 * time.Second),
		},

		FeatureHTTPTriggerNewExecutionIDsActivePeriod:     disabledFeatureTimeRange,
		FeatureChainCapabilityHashBasedOCRActivePeriod:    disabledFeatureTimeRange,
		FeatureEVMWriteReportL1FeeActivePeriod:            disabledFeatureTimeRange,
		FeatureAptosWriteReportBlockTimestampActivePeriod: disabledFeatureTimeRange,
		FeatureEVMWriteReportBlockTimestampActivePeriod:   disabledFeatureTimeRange,
		// ON by default: covers all possible timestamps including zero time.Time{},
		// so WorkflowTag is included in the hash matching current prod behavior.
		// After rollout, set to far-future window to exclude WorkflowTag.
		FeatureRequestHashIncludeWorkflowTagActivePeriod: TimeRange(
			time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC), year2100),
		// OFF by default: the workflow_specs_v2.workflow_tag reconcile backfill
		// is intentionally disabled on a fresh deploy. Ops narrows the range to
		// cover "now" only after FeatureRequestHashIncludeWorkflowTag is muted
		// on every DON member, so DBs can heal without producing tag-driven
		// hash divergence during the fill window.
		FeatureWorkflowTagBackfillActivePeriod:               disabledFeatureTimeRange,
		FeatureConsensusStricterMedianQuorumActivePeriod:     disabledFeatureTimeRange,
		FeatureConsensusIncludeAllTimestampsActivePeriod:     disabledFeatureTimeRange,
		FeatureVaultGetSecretsDirectlyActivePeriod:           disabledFeatureTimeRange,
		FeatureShadowTriggerModeActivePeriod:                 disabledFeatureTimeRange,
		FeatureTriggerConsensusEnabledActivePeriod:           disabledFeatureTimeRange,
		FeatureExecutionMetadataActivePeriod:                 disabledFeatureTimeRange,
		FeatureConfidentialWorkflowEventMetadataActivePeriod: disabledFeatureTimeRange,
	},
}

type Schema struct {
	WorkflowLimit                     Setting[int] `unit:"{workflow}"`
	WorkflowExecutionConcurrencyLimit Setting[int] `unit:"{workflow}"`
	GatewayIncomingPayloadSizeLimit   Setting[config.Size]
	GatewayVaultManagementEnabled     Setting[bool] `featureflag:"true"`
	// Deprecated: feature flag has been retired; behavior is now always enabled.
	VaultJWTAuthEnabled                         Setting[bool] `featureflag:"true"`
	CentralizedWorkflowOwnerVerificationEnabled Setting[bool] `featureflag:"true"`
	// RemoteExecutableWorkflowDONBindingEnabled, when true, makes the remote
	// executable capability server reject any request whose
	// RequestMetadata.WorkflowDonID does not match the authenticated calling DON
	// (msg.CallerDonId). Binds caller-supplied WorkflowDonID to the authenticated
	// sender DON so it cannot be spoofed by a colluding calling DON.
	RemoteExecutableWorkflowDONBindingEnabled Setting[bool] `featureflag:"true"`
	// CoordinatedEngineEnabled selects the coordinated engine over the legacy
	// trigger-owning Engine for newly created workflows, on every workflow of the node.
	//
	// Deprecated: use global.PerWorkflow.CoordinatedEngineEnabled (node default), or
	// org.<id>/owner.<addr>/workflow.<id>.PerWorkflow.CoordinatedEngineEnabled (one
	// tenant) instead. While this one is still read, true here enables every workflow
	// whatever the per-workflow setting says.
	CoordinatedEngineEnabled Setting[bool]
	// ShardingFailoverEnabled, when true, makes a sharded workflow DON cache
	// trigger events for workflows owned by another shard (instead of dropping
	// them) so it can take over execution if the owning shard fails. Only
	// applies when sharding is enabled on the node.
	ShardingFailoverEnabled Setting[bool] `featureflag:"true"`
	// TimeoutBasedFailover, when true, makes a shard that
	// cached a trigger event for a workflow owned by another shard execute
	// the cached event itself if no execution outcome from the owning shard
	// arrives within TimeoutBasedFailoverWindow. Covers an owning shard dying
	// silently, where no execution status update is ever sent. Only applies
	// when ShardingFailoverEnabled is true.
	TimeoutBasedFailover Setting[bool] `featureflag:"true"`
	// TimeoutBasedFailoverWindow is how long a cached trigger event waits for
	// the owning shard's execution outcome before the caching shard may
	// execute it itself.
	TimeoutBasedFailoverWindow Setting[time.Duration]
	// ShardOwnershipCheckTimeout bounds one shard ownership lookup, made when a
	// trigger event is admitted on a sharded node. A lookup that runs out is
	// treated as an orchestrator error, so the event is denied. The default
	// is the same 15s the orchestrator client used before this setting existed.
	ShardOwnershipCheckTimeout      Setting[time.Duration]
	TenantID                        Setting[uint64]
	VaultOrgIdAsSecretOwnerEnabled  Setting[bool] `featureflag:"true"` // Deprecated
	PropagateOrgIDInRequestMetadata Setting[bool] `featureflag:"true"`
	VaultBase64EncodingEnabled      Setting[bool] `featureflag:"true"`
	VaultForceEmptyOCRRounds        Setting[bool] `featureflag:"true"`
	// Deprecated: feature flag has been retired; behavior is now always enabled.
	VaultOptimizationsEnabled Setting[bool] `featureflag:"true"`
	// Deprecated: feature flag has been retired; behavior is now always enabled.
	VaultGetSecretsShareAggregationIncludesPublicKeys Setting[bool] `featureflag:"true"`
	VaultOwnerAddressCanonicalizationEnabled          Setting[bool] `featureflag:"true"`
	// Deprecated: feature flag has been retired; behavior is now always enabled.
	VaultJSONOmitUnpopulatedEnabled Setting[bool] `featureflag:"true"`
	// Deprecated: feature flag has been retired; behavior is now always enabled.
	VaultGetSecretsRelaxedConsensusEnabled Setting[bool] `featureflag:"true"`
	// Deprecated: feature flag has been retired; behavior is now always enabled.
	VaultIncludeInvalidPendingItemsEnabled Setting[bool] `featureflag:"true"`
	VaultPendingQueueStallThreshold        Setting[int]  `unit:"{observation}"`
	// Deprecated: feature flag has been retired; behavior is now always enabled.
	VaultSignedResponseRequestIDEnabled         Setting[bool] `featureflag:"true"`
	VaultZoneBWorkflowGetSecretsRestrictEnabled Setting[bool] `featureflag:"true"`
	// VaultGetSecretsIncludePublicKeyEnabled, when true, makes the Vault plugin
	// include the raw Vault public key (the key used to produce the shares) in the
	// GetSecrets OCR response body, so decrypt-side callers read it live from the
	// response instead of from CapReg / static config. Gate flag consumed in the
	// Vault plugin.
	VaultGetSecretsIncludePublicKeyEnabled Setting[bool] `featureflag:"true"`
	// VaultPublicKeyEncryptOnlyEnabled, when true, makes the Vault capability's
	// GetPublicKey return only the stable encrypt-only sub-key (Group/G_bar/H,
	// without the per-recipient HArray), so encrypt-only consumers (e.g. the CRE
	// CLI) are unaffected by reshares. Atomic feature flag consumed in the Vault
	// capability; flip in lockstep with the on-chain CapReg VaultPublicKey write.
	VaultPublicKeyEncryptOnlyEnabled      Setting[bool] `featureflag:"true"`
	GatewayHTTPGlobalRate                 Setting[config.Rate]
	GatewayHTTPPerNodeRate                Setting[config.Rate]
	GatewayConfidentialRelayGlobalRate    Setting[config.Rate]
	GatewayConfidentialRelayPerNodeRate   Setting[config.Rate]
	GatewayHTTPActionMtlsRequestRate      Setting[config.Rate]
	GatewayHTTPActionMtlsConcurrencyLimit Setting[int] `unit:"{request}"`
	// GatewayHTTPActionOutboundConcurrencyLimit bounds the number of outbound HTTP action
	// requests the gateway will have in flight at once, across all nodes. Sized to
	// GatewayHTTPGlobalRate's ceiling (500rps burst) times observed p99.9 outbound latency
	// (~1.75s in production-mainnet), so this never binds tighter than the rate limit already
	// permits: 500 * 1.75 ~= 875.
	GatewayHTTPActionOutboundConcurrencyLimit Setting[int] `unit:"{request}"`
	// GatewayHTTPActionOutboundPerNodeConcurrencyLimit bounds the number of outbound HTTP
	// action requests the gateway will have in flight for a single node, so one node cannot
	// occupy every slot in GatewayHTTPActionOutboundConcurrencyLimit. Sized the same way as
	// GatewayHTTPActionOutboundConcurrencyLimit, against GatewayHTTPPerNodeRate's ceiling
	// (100rps burst): 100 * 1.75 ~= 175.
	GatewayHTTPActionOutboundPerNodeConcurrencyLimit Setting[int] `unit:"{request}"`
	// GatewayHTTPActionResponseSizeLimit caps the response body the gateway reads for a single
	// outbound HTTP action, whatever maxBytes the node asks for. Nodes are not trusted to enforce
	// PerWorkflow.HTTPAction.ResponseSizeLimit, so this must be at least the largest value of that
	// limit granted to any workflow; a larger response fails to read.
	GatewayHTTPActionResponseSizeLimit Setting[config.Size]
	// GatewayHTTPActionCacheSizeLimit caps the estimated memory held by the gateway's HTTP action
	// response cache. Storing a response that would exceed it evicts the oldest cached responses.
	GatewayHTTPActionCacheSizeLimit Setting[config.Size]
	// GatewayHTTPActionCacheEntrySizeLimit is the largest single response, as estimated in memory,
	// that the gateway's HTTP action response cache stores; larger responses are returned to the node
	// but not cached. Sized as GatewayHTTPActionResponseSizeLimit plus the gateway HTTP client's 1mb
	// response header limit twice, since a cached response holds its headers in two forms.
	GatewayHTTPActionCacheEntrySizeLimit Setting[config.Size]
	// GatewayHTTPActionCacheEntryLimit caps the number of responses in the gateway's HTTP action
	// response cache. Storing a response beyond it evicts the oldest cached response.
	GatewayHTTPActionCacheEntryLimit Setting[int] `unit:"{entry}"`
	// DispatcherGlobalRate bounds inbound P2P message rate across all senders.
	DispatcherGlobalRate Setting[config.Rate]
	// DispatcherPerSenderRate bounds inbound P2P message rate per sender.
	DispatcherPerSenderRate Setting[config.Rate]
	// CentralTriggerEventQueueLimit is the node-wide cap on trigger events buffered in the
	// central trigger queue, across all workflows and orgs. It is re-read on every Put; when
	// the queue is full, new events are dropped (and counted) rather than blocking.
	CentralTriggerEventQueueLimit Setting[int] `unit:"{trigger}"`
	// CentralTriggerQueueDrainInterval is how often the central trigger queue is drained. The default
	// matches the expected OCR round interval. The drainer raises values below 200ms to 200ms.
	CentralTriggerQueueDrainInterval Setting[time.Duration]
	// How long past their deadline to expire consensus queue entries
	ConsensusQueueExpirationGraceInterval Setting[time.Duration]
	// FeatureConsensusQueueKVDrainActivePeriod drains the KV queue of the consensus queue plugin, as a recovery mechanism.
	FeatureConsensusQueueKVDrainActivePeriod Setting[Range[config.Timestamp]] `featureflag:"true"`
	TriggerRegistrationStatusUpdateTimeout   Setting[time.Duration]

	BaseTriggerRetryInterval   Setting[time.Duration]
	BaseTriggerMaxRetries      Setting[int] `unit:"{attempt}"`
	BaseTriggerPruneAge        Setting[time.Duration]
	BaseTriggerMaxSendsPerTick Setting[int] `unit:"{event}"`

	// WASMPollOneoffSubscriptionLimit bounds nsubscriptions in the WASI
	// poll_oneoff host call. Checked against the Go wasip1 runtime
	// (https://cs.opensource.google/go/go/+/refs/tags/go1.26.2:src/runtime/netpoll_wasip1.go),
	// which never needs more than one.
	WASMPollOneoffSubscriptionLimit Setting[int] `unit:"{subscription}"`

	// WorkflowRegistryMaxResultsPerQuery is the maximum page size the workflow syncer uses for paged
	// eth_call reads of the WorkflowRegistry contract (getWorkflowListByDON and
	// getActiveAllowlistedRequestsReverse). Each item costs gas to read, so a page that is too large
	// exceeds the RPC node's eth_call gas cap (e.g. 16,777,216) and the call fails. The syncer also
	// halves the page size automatically when it sees such an error. It is re-read every sync tick.
	WorkflowRegistryMaxResultsPerQuery Setting[int] `unit:"{workflow}"`

	// Deprecated: Use global.PerOwner.VaultCiphertextSizeLimit (global) or owner.<addr>.PerOwner.VaultCiphertextSizeLimit (per owner) instead.
	VaultCiphertextSizeLimit          Setting[config.Size]
	VaultShareSizeLimit               Setting[config.Size]
	VaultIdentifierKeySizeLimit       Setting[config.Size]
	VaultIdentifierOwnerSizeLimit     Setting[config.Size]
	VaultIdentifierNamespaceSizeLimit Setting[config.Size]
	VaultPluginBatchSizeLimit         Setting[int] `unit:"{request}"`
	VaultRequestBatchSizeLimit        Setting[int] `unit:"{request}"`
	VaultPendingQueueWriteSizeLimit   Setting[int] `unit:"{request}"`

	VaultMaxQuerySizeLimit                                   Setting[config.Size]
	VaultMaxObservationSizeLimit                             Setting[config.Size]
	VaultMaxReportsPlusPrecursorSizeLimit                    Setting[config.Size]
	VaultMaxReportSizeLimit                                  Setting[config.Size]
	VaultMaxReportCount                                      Setting[int]
	VaultMaxKeyValueModifiedKeysPlusValuesSizeLimit          Setting[config.Size]
	VaultMaxKeyValueModifiedKeys                             Setting[int]
	VaultMaxBlobPayloadSizeLimit                             Setting[config.Size]
	VaultMaxPerOracleUnexpiredBlobCumulativePayloadSizeLimit Setting[config.Size]
	VaultMaxPerOracleUnexpiredBlobCount                      Setting[int]

	MissingRequestRecoveryEnabled Setting[bool] `featureflag:"true"`

	DonTimeSequencedTimestampsActivePeriod Setting[Range[config.Timestamp]] `featureflag:"true"`
	CRONV2ActivePeriod                     Setting[Range[config.Timestamp]] `featureflag:"true"`
	ConsensusV2ActivePeriod                Setting[Range[config.Timestamp]] `featureflag:"true"`

	// Confidential Compute (San Marino framework) node-level settings.
	ConfidentialCompute confidentialCompute

	PerOrg      Orgs      `scope:"org"`
	PerOwner    Owners    `scope:"owner"`
	PerWorkflow Workflows `scope:"workflow"`
}
type Orgs struct {
	BaseTriggerRetransmitEnabled      Setting[bool]
	WorkflowExecutionConcurrencyLimit Setting[int] `unit:"{workflow}"`
	ZeroBalancePruningTimeout         Setting[time.Duration]
	// BillingFault* drop and perturb deterministic samples of this org's usage records so the billing reconcilers can measure recall; rates are 0..1 and 0 is off. Set them per org only; the global key would fault every org.
	BillingFaultDropRate Setting[float64]
	// BillingFaultPerturbRate selects records to perturb; drop wins when both select.
	BillingFaultPerturbRate Setting[float64]
	// BillingFaultPerturbDelta is the perturb magnitude; each event deterministically adds or subtracts it, clamped at 0.
	BillingFaultPerturbDelta Setting[int64]
	// BillingFaultNodeRate is the fraction of nodes that apply a perturb.
	BillingFaultNodeRate Setting[float64]
	HTTPAction           perOrgHTTPAction
}

type Owners struct {
	WorkflowLimit                     Setting[int] `unit:"{workflow}"`
	WorkflowExecutionConcurrencyLimit Setting[int] `unit:"{workflow}"`
	VaultCiphertextSizeLimit          Setting[config.Size]
	VaultSecretsLimit                 Setting[int] `unit:"{secret}"`

	// VaultZoneBGetSecretsAllowed allowlists this owner for vault GetSecrets
	// reads originating from a zone-b workflow DON. Only consulted when the
	// global VaultZoneBWorkflowGetSecretsRestrictEnabled gate is open and the
	// calling DON is in the zone-b family. Defaults to false (deny).
	VaultZoneBGetSecretsAllowed Setting[bool] `featureflag:"true"`

	// ConfidentialCompute holds the per-workflow-owner Confidential Compute settings.
	ConfidentialCompute ownerConfidentialCompute
}

type Workflows struct {
	TriggerRegistrationsTimeout Setting[time.Duration]
	TriggerSubscriptionTimeout  Setting[time.Duration]
	TriggerSubscriptionLimit    Setting[int] `unit:"{subscription}"`
	TriggerEventQueueLimit      Setting[int] `unit:"{trigger}"`
	TriggerEventQueueTimeout    Setting[time.Duration]

	CapabilityConcurrencyLimit Setting[int] `unit:"{capability}"`
	CapabilityCallTimeout      Setting[time.Duration]

	SecretsConcurrencyLimit Setting[int] `unit:"{secret}"`

	// CapabilityAwaitBatchLimit and SecretsAwaitBatchLimit bound the number of IDs in a single
	// await_capabilities / await_secrets host call, so that a guest can't make the host allocate
	// memory proportional to an arbitrarily large request.
	CapabilityAwaitBatchLimit Setting[int] `unit:"{capability}"`
	SecretsAwaitBatchLimit    Setting[int] `unit:"{secret}"`

	ExecutionConcurrencyLimit Setting[int] `unit:"{workflow}"`
	ExecutionTimeout          Setting[time.Duration]
	ExecutionResponseLimit    Setting[config.Size]
	// ExecutionResponseLimitEnforced makes the host reject guest responses over ExecutionResponseLimit.
	ExecutionResponseLimitEnforced Setting[bool] `featureflag:"true"`
	ExecutionTimestampsEnabled     Setting[bool] `featureflag:"true"`

	// CoordinatedEngineEnabled selects the coordinated engine over the legacy
	// trigger-owning Engine. It is read only when an engine is created, so a change
	// applies to a workflow the next time its engine is created.
	CoordinatedEngineEnabled Setting[bool] `featureflag:"true"`

	WASMMemoryLimit               Setting[config.Size]
	WASMTableElementsLimit        Setting[int] `unit:"{element}"`
	WASMBinarySizeLimit           Setting[config.Size]
	WASMCompressedBinarySizeLimit Setting[config.Size]
	WASMConfigSizeLimit           Setting[config.Size]
	WASMSecretsSizeLimit          Setting[config.Size]

	LogLineLimit  Setting[config.Size]
	LogEventLimit Setting[int] `unit:"{log}"`

	UserMetricEnabled          Setting[bool]
	UserMetricPayloadLimit     Setting[config.Size]
	UserMetricNameLengthLimit  Setting[int] `unit:"{char}"`
	UserMetricLabelsPerMetric  Setting[int] `unit:"{label}"`
	UserMetricLabelValueLength Setting[int] `unit:"{char}"`

	ChainAllowed SettingMap[bool]

	CRONTrigger cronTrigger
	HTTPTrigger httpTrigger
	LogTrigger  logTrigger

	ChainWrite            chainWrite
	ChainRead             chainRead
	Consensus             consensus
	HTTPAction            httpAction
	ConfidentialHTTP      confidentialHTTP
	ConfidentialWorkflows confidentialWorkflows
	Secrets               secrets
	DONTime               donTime

	FeatureHTTPTriggerNewExecutionIDsActivePeriod     Setting[Range[config.Timestamp]] `featureflag:"true"`
	FeatureChainCapabilityHashBasedOCRActivePeriod    Setting[Range[config.Timestamp]] `featureflag:"true"`
	FeatureEVMWriteReportL1FeeActivePeriod            Setting[Range[config.Timestamp]] `featureflag:"true"`
	FeatureAptosWriteReportBlockTimestampActivePeriod Setting[Range[config.Timestamp]] `featureflag:"true"`
	FeatureEVMWriteReportBlockTimestampActivePeriod   Setting[Range[config.Timestamp]] `featureflag:"true"`
	FeatureRequestHashIncludeWorkflowTagActivePeriod  Setting[Range[config.Timestamp]] `featureflag:"true"`
	FeatureWorkflowTagBackfillActivePeriod            Setting[Range[config.Timestamp]] `featureflag:"true"`
	FeatureConsensusStricterMedianQuorumActivePeriod  Setting[Range[config.Timestamp]] `featureflag:"true"`
	FeatureConsensusIncludeAllTimestampsActivePeriod  Setting[Range[config.Timestamp]] `featureflag:"true"`
	FeatureVaultGetSecretsDirectlyActivePeriod        Setting[Range[config.Timestamp]] `featureflag:"true"`
	// FeatureShadowTriggerModeActivePeriod is the window in which coordinated trigger events are also
	// copied to the central trigger queue. Each event is checked against the time it was observed, so
	// every node switches at the same moment.
	FeatureShadowTriggerModeActivePeriod Setting[Range[config.Timestamp]] `featureflag:"true"`
	// FeatureTriggerConsensusEnabledActivePeriod is the window in which coordinated trigger events go
	// only to the central trigger queue, and only the consensus-queue plugin starts them. Like the
	// shadow window, each event is checked against the time it was observed. It takes precedence over
	// FeatureShadowTriggerModeActivePeriod when both windows contain an event, so the two may overlap.
	// Only move a boundary to a future time later than settings propagation plus the trigger event
	// queue timeout; a boundary moved into the past can route and start in-flight events differently.
	// Requires the consensus-queue plugin and the coordinated engine on every node in the workflow DON;
	// without them, events in this window are never started.
	FeatureTriggerConsensusEnabledActivePeriod Setting[Range[config.Timestamp]] `featureflag:"true"`
	// FeatureExecutionMetadataActivePeriod is the window in which the engine populates
	// WorkflowExecutionMetadata in the ExecuteRequest sent to the workflow module. It changes the
	// request bytes, which confidential workflows hash across nodes, so it is checked against the
	// execution timestamp (DON time) and every node switches at the same moment. Enable it only after
	// every node in the workflow DON runs a version that supports it. Requires
	// PerWorkflow.ExecutionTimestampsEnabled; without an execution timestamp it stays off. Subscribe
	// requests have no execution timestamp, so the node's local clock is used for them.
	FeatureExecutionMetadataActivePeriod Setting[Range[config.Timestamp]] `featureflag:"true"`
	// FeatureConfidentialWorkflowEventMetadataActivePeriod is the window in which the engine
	// populates the workflow registry address, registry chain selector and engine version on
	// RequestMetadata for confidential-workflows capability requests, so events re-emitted by the
	// confidential compute host carry them. The fields change the request bytes that confidential
	// workflows hash across nodes, so the window is checked against the execution timestamp (DON
	// time) and every node switches at the same moment. Enable it only after every node in the
	// workflow DON runs a version that populates them.
	FeatureConfidentialWorkflowEventMetadataActivePeriod Setting[Range[config.Timestamp]] `featureflag:"true"`
}

type cronTrigger struct {
	FastestScheduleInterval Setting[time.Duration]
}
type httpTrigger struct {
	RateLimit Setting[config.Rate]
}
type logTrigger struct {
	EventRateLimit           Setting[config.Rate]
	EventSizeLimit           Setting[config.Size]
	FilterAddressLimit       Setting[int] `unit:"{address}"`
	FilterTopicsPerSlotLimit Setting[int] `unit:"{topic}"`
}
type chainWrite struct {
	TargetsLimit    Setting[int]         `unit:"{target}"`
	ReportSizeLimit Setting[config.Size] // Deprecated

	EVM     evmChainWrite
	Solana  solanaChainWrite
	Aptos   aptosChainWrite
	Stellar stellarChainWrite
}
type solanaChainWrite struct {
	ReportSizeLimit Setting[config.Size]
	GasLimit        SettingMap[uint32] `unit:"{gas}"`
}
type aptosChainWrite struct {
	ReportSizeLimit Setting[config.Size]
	GasLimit        SettingMap[uint64] `unit:"{gas}"`
}
type stellarChainWrite struct {
	ReportSizeLimit Setting[config.Size]
	MaxResourceFee  SettingMap[uint64] `unit:"{stroop}"`
}
type evmChainWrite struct {
	TransactionGasLimit Setting[uint64]    `unit:"{gas}"` // Deprecated
	GasLimit            SettingMap[uint64] `unit:"{gas}"`
	ReportSizeLimit     Setting[config.Size]
}
type chainRead struct {
	CallLimit          Setting[int]    `unit:"{call}"`
	LogQueryBlockLimit Setting[uint64] `unit:"{block}"`
	PayloadSizeLimit   Setting[config.Size]
	Solana             solanaChainRead
}
type solanaChainRead struct {
	BatchItemLimit   Setting[int] `unit:"{item}"`
	PayloadSizeLimit Setting[config.Size]
}
type httpAction struct {
	CallLimit         Setting[int] `unit:"{call}"`
	CacheAgeLimit     Setting[time.Duration]
	ConnectionTimeout Setting[time.Duration]
	RequestSizeLimit  Setting[config.Size]
	ResponseSizeLimit Setting[config.Size]
	GatewayProxyDonID Setting[string]
}
type perOrgHTTPAction struct {
	MtlsRateLimit Setting[config.Rate]
}
type confidentialHTTP struct {
	CallLimit         Setting[int] `unit:"{call}"`
	ConnectionTimeout Setting[time.Duration]
	RequestSizeLimit  Setting[config.Size]
	ResponseSizeLimit Setting[config.Size]
}

// confidentialCompute holds node-level Confidential Compute (San Marino
// framework) settings. These are global scope (no scope tag), like the other
// top-level settings.
type confidentialCompute struct {
	GlobalRate              Setting[config.Rate]
	MaxRetries              Setting[int] `unit:"{attempt}"`
	RetryBackoff            Setting[time.Duration]
	SecretsCacheEnabled     Setting[bool]
	EnclaveRequestTimeout   Setting[time.Duration]
	PublicKeyRequestTimeout Setting[time.Duration]

	// ConfidentialHTTPVaultGetSecretsDirectlyActivePeriod gates the confidential
	// compute pre-fetch Vault GetSecrets path. It is ANDed with the per-workflow
	// PerWorkflow.FeatureVaultGetSecretsDirectlyActivePeriod and evaluated against
	// the execution timestamp so every capability DON node switches together.
	// Currently only the Confidential HTTP capability uses the pre-fetch path.
	ConfidentialHTTPVaultGetSecretsDirectlyActivePeriod Setting[Range[config.Timestamp]] `featureflag:"true"`

	// ConfidentialRelayHandlerTimeout bounds how long a relay-DON node may spend
	// serving one confidential relay request from the gateway: attestation
	// validation, the DON authorization checks, and the vault or capability call
	// it proxies.
	//
	// This is the server side of the exchange EnclaveRequestTimeout bounds on the
	// client side, so it should not exceed that value. The enclave derives its
	// gateway HTTP timeout from EnclaveRequestTimeout, so a node still working
	// past that point can only produce a response nobody is waiting for.
	ConfidentialRelayHandlerTimeout Setting[time.Duration]

	// RelayResponseCache configures the relay-DON node's completed-response memo.
	RelayResponseCache ccRelayResponseCache

	InsecureSkipTLSVerify   Setting[bool]
	EnclaveRefreshInterval  Setting[time.Duration]
	PublicKeyRetriesMax     Setting[int] `unit:"{attempt}"`
	PublicKeyRetriesBackoff Setting[time.Duration]
	PublicKeyCache          CCPublicKeyCache
	Session                 CCSession

	// HTTP and Workflows hold the per-capability overrides of the fields above.
	// A capability is expected to read its own group first and fall back to the
	// corresponding shared field when the key is unset.
	HTTP      ConfidentialComputePerCapability
	Workflows ConfidentialComputePerCapability
}

// ConfidentialComputePerCapability holds the node-local Confidential Compute
// settings one capability can tune independently of the other. Each capability
// runs its own enclave pool, built from that capability's on-chain config, so
// its client-side cache and session settings are independent too.
type ConfidentialComputePerCapability struct {
	GlobalRate              Setting[config.Rate]
	MaxRetries              Setting[int] `unit:"{attempt}"`
	RetryBackoff            Setting[time.Duration]
	SecretsCacheEnabled     Setting[bool]
	EnclaveRequestTimeout   Setting[time.Duration]
	PublicKeyRequestTimeout Setting[time.Duration]
	PublicKeyRetriesMax     Setting[int] `unit:"{attempt}"`
	PublicKeyRetriesBackoff Setting[time.Duration]
	EnclaveRefreshInterval  Setting[time.Duration]
	PublicKeyCache          CCPublicKeyCache
	Session                 CCSession
}

// Keeping a single value for both capability groups means the two start out
// identical, which is what makes an unset group behave exactly like the shared
// settings it falls back to.
var defaultConfidentialComputePerCapability = ConfidentialComputePerCapability{
	GlobalRate:              Rate(rate.Limit(1000), 1000),
	MaxRetries:              Int(3),
	RetryBackoff:            Duration(2 * time.Second),
	SecretsCacheEnabled:     Bool(false),
	EnclaveRequestTimeout:   Duration(30 * time.Second),
	PublicKeyRequestTimeout: Duration(5 * time.Second),
	PublicKeyRetriesMax:     Int(2),
	PublicKeyRetriesBackoff: Duration(5 * time.Second),
	EnclaveRefreshInterval:  Duration(10 * time.Second),
	PublicKeyCache:          defaultCCPublicKeyCache,
	Session:                 defaultCCSession,
}

// Shared by the node-level settings and every per-capability group, so an
// unset group resolves to exactly the same defaults as the shared settings.
var defaultCCPublicKeyCache = CCPublicKeyCache{
	Enabled:                 Bool(true),
	TTL:                     Duration(5 * time.Minute),
	MaxTTL:                  Duration(30 * time.Minute),
	CleanupInterval:         Duration(10 * time.Minute),
	TTLBufferPercent:        Float64(0.1),
	ProactiveRefreshEnabled: Bool(true),
	RefreshIntervalPercent:  Float64(0),
	MinRefreshInterval:      Duration(10 * time.Second),
	RefreshTimeout:          Duration(5 * time.Second),
}

var defaultCCSession = CCSession{
	PersistenceEnabled: Bool(true),
	HeaderName:         String("Sticky-Session-A"),
}

var defaultOwnerConfidentialComputePerCapability = OwnerConfidentialComputePerCapability{
	Rate: Rate(rate.Limit(1000), 1000),
}

// ccRelayResponseCache holds the relay-DON node's completed-response memo
// settings. The memo lets an enclave retry — a re-fan-out after a gateway
// rotation or per-request timeout — return the already-computed signed result
// instead of re-executing the capability or re-fetching from the vault.
type ccRelayResponseCache struct {
	// TTL bounds how long a completed signed result stays in the memo. It should
	// exceed EnclaveRequestTimeout so a retry issued within the enclave's own
	// deadline still hits the memo, but it need not live longer: the enclave
	// stops retrying once it has quorum.
	TTL Setting[time.Duration]

	// CleanupInterval is how often expired entries are swept from the memo.
	CleanupInterval Setting[time.Duration]
}

// CCPublicKeyCache holds executor-side enclave ephemeral public-key cache settings.
type CCPublicKeyCache struct {
	Enabled                 Setting[bool]
	TTL                     Setting[time.Duration]
	MaxTTL                  Setting[time.Duration]
	CleanupInterval         Setting[time.Duration]
	TTLBufferPercent        Setting[float64]
	ProactiveRefreshEnabled Setting[bool]
	RefreshIntervalPercent  Setting[float64]
	MinRefreshInterval      Setting[time.Duration]
	RefreshTimeout          Setting[time.Duration]
}

// CCSession holds executor-side sticky-session settings for enclave routing.
type CCSession struct {
	PersistenceEnabled Setting[bool]
	HeaderName         Setting[string]
}

// ownerConfidentialCompute holds the per-workflow-owner Confidential Compute settings.
type ownerConfidentialCompute struct {
	Rate Setting[config.Rate]

	// HTTP and Workflows hold the per-capability overrides of Rate, resolved the
	// same way as the node-level groups: the capability's own value first, then
	// the shared Rate above.
	HTTP      OwnerConfidentialComputePerCapability
	Workflows OwnerConfidentialComputePerCapability
}

// OwnerConfidentialComputePerCapability holds the per-owner Confidential Compute
// settings one capability can tune independently of the other.
type OwnerConfidentialComputePerCapability struct {
	Rate Setting[config.Rate]
}

type confidentialWorkflows struct {
	// Enabled gates the confidential-workflows capability. When false, confidential
	// workflow executions are rejected. Scoped per workflow/owner/org/global so it
	// can be toggled in production without a redeploy.
	Enabled Setting[bool]
}
type secrets struct {
	CallLimit Setting[int] `unit:"{call}"`
}
type consensus struct {
	ObservationSizeLimit Setting[config.Size]
	CallLimit            Setting[int] `unit:"{call}"`
}

type donTime struct {
	RequestTimeout Setting[time.Duration]
}

// FeatureFlag identifies a setting marked as a feature flag in the Schema.
type FeatureFlag struct {
	Key   string
	Scope Scope
}

// FeatureFlagKeys is an interim inventory of flags; CRE Flags 2.0 is expected to supersede the struct tag.
// It returns every setting marked `featureflag:"true"` in Schema, across all scopes, in schema order.
// Schema, not value shape or key naming, is the source of truth for what is a feature flag.
func FeatureFlagKeys() []FeatureFlag {
	infos, err := Infos(&Default)
	if err != nil {
		panic(err) // Default is validated by InitConfig at init
	}
	var flags []FeatureFlag
	for _, i := range infos {
		if i.FeatureFlag {
			flags = append(flags, FeatureFlag{Key: i.Key, Scope: i.Scope})
		}
	}
	return flags
}
