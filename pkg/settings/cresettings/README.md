# CRE Settings

```mermaid
---
title: Legend
---
flowchart
    bound{{Bound}}
    gate[/Gate\]
    queue[[Queue]]
    rate[\Rate/]
    resource([Resource])
    time>Time]
    setting[(Setting)]
    
    bound:::bound
    gate:::gate
    queue:::queue
    rate:::rate
    resource:::resource
    time:::time
    setting:::setting

    classDef bound stroke:#f00
    classDef gate stroke:#0f0
    classDef queue stroke:#00f
    classDef rate stroke:#ff0
    classDef resource stroke:#f0f
    classDef time stroke:#0ff
    classDef setting stroke:#999
```


```mermaid
---
title: Limits
---
flowchart
    subgraph handleRequest[httpServer/websocketServer.handleRequest]
        GatewayIncomingPayloadSizeLimit{{GatewayIncomingPayloadSizeLimit}}:::bound
%%        TODO GatewayVaultManagementEnabled
        VaultJWTAuthEnabled[/VaultJWTAuthEnabled\]:::gate
        %% Deprecated: feature flag has been retired; behavior is now always enabled.
        VaultOrgIdAsSecretOwnerEnabled[/VaultOrgIdAsSecretOwnerEnabled\]:::gate
        TenantID[(TenantID)]:::setting
        PropagateOrgIDInRequestMetadata[/PropagateOrgIDInRequestMetadata\]:::gate
        VaultBase64EncodingEnabled[/VaultBase64EncodingEnabled\]:::gate
        VaultForceEmptyOCRRounds[/VaultForceEmptyOCRRounds\]:::gate
        %% Deprecated: feature flag has been retired; behavior is now always enabled.
        VaultOptimizationsEnabled[/VaultOptimizationsEnabled\]:::gate
        %% Deprecated: feature flag has been retired; behavior is now always enabled.
        VaultGetSecretsShareAggregationIncludesPublicKeys[/VaultGetSecretsShareAggregationIncludesPublicKeys\]:::gate
        VaultOwnerAddressCanonicalizationEnabled[/VaultOwnerAddressCanonicalizationEnabled\]:::gate
        %% Deprecated: feature flag has been retired; behavior is now always enabled.
        VaultJSONOmitUnpopulatedEnabled[/VaultJSONOmitUnpopulatedEnabled\]:::gate
        %% Deprecated: feature flag has been retired; behavior is now always enabled.
        VaultGetSecretsRelaxedConsensusEnabled[/VaultGetSecretsRelaxedConsensusEnabled\]:::gate
        %% Deprecated: feature flag has been retired; behavior is now always enabled.
        VaultIncludeInvalidPendingItemsEnabled[/VaultIncludeInvalidPendingItemsEnabled\]:::gate
        VaultPendingQueueStallThreshold{{VaultPendingQueueStallThreshold}}:::bound
        %% Deprecated: feature flag has been retired; behavior is now always enabled.
        VaultSignedResponseRequestIDEnabled[/VaultSignedResponseRequestIDEnabled\]:::gate
        VaultZoneBWorkflowGetSecretsRestrictEnabled[/VaultZoneBWorkflowGetSecretsRestrictEnabled\]:::gate
        VaultGetSecretsIncludePublicKeyEnabled[/VaultGetSecretsIncludePublicKeyEnabled\]:::gate
        VaultPublicKeyEncryptOnlyEnabled[/VaultPublicKeyEncryptOnlyEnabled\]:::gate
        PerOwner.VaultZoneBGetSecretsAllowed[/PerOwner.VaultZoneBGetSecretsAllowed\]:::gate
    end

    subgraph executableServer[remote executable capability server.OnMessage]
        RemoteExecutableWorkflowDONBindingEnabled[/RemoteExecutableWorkflowDONBindingEnabled\]:::gate
    end

    subgraph HandleNodeMessage[gatewayHandler.HandleNodeMessage]
%%      DON nodes → gateway (separate from the inbound trigger flow)
        GatewayHTTPGlobalRate[\GatewayHTTPGlobalRate/]:::rate
        GatewayHTTPPerNodeRate[\GatewayHTTPPerNodeRate/]:::rate
        GatewayConfidentialRelayGlobalRate[\GatewayConfidentialRelayGlobalRate/]:::rate
        GatewayConfidentialRelayPerNodeRate[\GatewayConfidentialRelayPerNodeRate/]:::rate
        GatewayHTTPActionMtlsRequestRate[\GatewayHTTPActionMtlsRequestRate/]:::rate
        GatewayHTTPActionMtlsConcurrencyLimit([GatewayHTTPActionMtlsConcurrencyLimit]):::resource
        GatewayHTTPActionOutboundConcurrencyLimit([GatewayHTTPActionOutboundConcurrencyLimit]):::resource
        GatewayHTTPActionOutboundPerNodeConcurrencyLimit([GatewayHTTPActionOutboundPerNodeConcurrencyLimit]):::resource
        GatewayHTTPActionResponseSizeLimit{{GatewayHTTPActionResponseSizeLimit}}:::bound
        GatewayHTTPActionCacheSizeLimit{{GatewayHTTPActionCacheSizeLimit}}:::bound
        GatewayHTTPActionCacheEntrySizeLimit{{GatewayHTTPActionCacheEntrySizeLimit}}:::bound
        GatewayHTTPActionCacheEntryLimit{{GatewayHTTPActionCacheEntryLimit}}:::bound
    end
%%    TODO unused
%%    PerOrg.ZeroBalancePruningTimeout

    subgraph applyFault[resourcemanager.ResourceManager.applyFault]
%%      usage meter records of an org, before emission
        PerOrg.BillingFaultDropRate[(PerOrg.BillingFaultDropRate)]:::setting
        PerOrg.BillingFaultPerturbRate[(PerOrg.BillingFaultPerturbRate)]:::setting
        PerOrg.BillingFaultPerturbDelta[(PerOrg.BillingFaultPerturbDelta)]:::setting
        PerOrg.BillingFaultNodeRate[(PerOrg.BillingFaultNodeRate)]:::setting
    end

    subgraph handleMessage[dispatcher.handleMessage]
%%      DON peer → DON peer P2P capability messages
        DispatcherGlobalRate[\DispatcherGlobalRate/]:::rate
        DispatcherPerSenderRate[\DispatcherPerSenderRate/]:::rate
    end

    subgraph CentralTriggerQueue.Put
%%      trigger coordinator reader → central trigger queue (pre-admission buffer)
        PerWorkflow.FeatureTriggerConsensusEnabledActivePeriod[/PerWorkflow.FeatureTriggerConsensusEnabledActivePeriod\]:::gate
        PerWorkflow.FeatureShadowTriggerModeActivePeriod[/PerWorkflow.FeatureShadowTriggerModeActivePeriod\]:::gate
        CentralTriggerEventQueueLimit{{CentralTriggerEventQueueLimit}}:::bound

        PerWorkflow.FeatureTriggerConsensusEnabledActivePeriod-->CentralTriggerEventQueueLimit
        PerWorkflow.FeatureShadowTriggerModeActivePeriod-->CentralTriggerEventQueueLimit
    end

    subgraph CentralTriggerQueue.Drain
%%      drainer → central trigger queue
        CentralTriggerQueueDrainInterval>CentralTriggerQueueDrainInterval]:::time
    end

    subgraph standardcapabilities.Delegate.NewServices
        CRONV2ActivePeriod[/CRONV2ActivePeriod\]:::gate
        ConsensusV2ActivePeriod[/ConsensusV2ActivePeriod\]:::gate
    end

    subgraph Store.FetchWorkflowArtifacts
        CentralizedWorkflowOwnerVerificationEnabled[/CentralizedWorkflowOwnerVerificationEnabled\]:::gate
        PerWorkflow.WASMConfigSizeLimit{{PerWorkflow.WASMConfigSizeLimit}}:::bound
        PerWorkflow.WASMBinarySizeLimit{{PerWorkflow.WASMBinarySizeLimit}}:::bound
        PerWorkflow.WASMSecretsSizeLimit{{PerWorkflow.WASMSecretsSizeLimit}}:::bound
    end

    subgraph host.NewModule
        PerWorkflow.WASMCompressedBinarySizeLimit{{PerWorkflow.WASMCompressedBinarySizeLimit}}:::bound
        WASMPollOneoffSubscriptionLimit{{WASMPollOneoffSubscriptionLimit}}:::bound
        PerWorkflow.CapabilityAwaitBatchLimit{{PerWorkflow.CapabilityAwaitBatchLimit}}:::bound
        PerWorkflow.SecretsAwaitBatchLimit{{PerWorkflow.SecretsAwaitBatchLimit}}:::bound
    end

    subgraph syncer.ContractWorkflowSource.ListWorkflowMetadata
        WorkflowRegistryMaxResultsPerQuery{{WorkflowRegistryMaxResultsPerQuery}}:::bound
    end

    subgraph syncer.tryEngineCreate
        CoordinatedEngineEnabled[/CoordinatedEngineEnabled\]:::gate
        PerWorkflow.CoordinatedEngineEnabled[/PerWorkflow.CoordinatedEngineEnabled\]:::gate
        ShardingFailoverEnabled[/ShardingFailoverEnabled\]:::gate
    end

    subgraph ShardFailoverManager.autoFailoverLoop
%%      cached trigger events whose failover window elapsed without an
%%      execution outcome from the owning shard
        TimeoutBasedFailover[/TimeoutBasedFailover\]:::gate
        TimeoutBasedFailoverWindow>TimeoutBasedFailoverWindow]:::time
    end

    subgraph ShardFailoverManager.checkShardOwnership
%%      trigger admission on a sharded node, before the event is queued
        ShardOwnershipCheckTimeout>ShardOwnershipCheckTimeout]:::time
    end

    subgraph Engine.init
%%        TODO move and replace with WorkflowLimit
        WorkflowLimit([WorkflowLimit]):::resource
        PerOwner.WorkflowLimit([PerOwner.WorkflowLimit]):::resource

        WorkflowLimit-->PerOwner.WorkflowLimit
    end
    
    subgraph Engine.runTriggerSubscriptionPhase
        TriggerRegistrationStatusUpdateTimeout([TriggerRegistrationStatusUpdateTimeout]):::time
        PerWorkflow.TriggerSubscriptionTimeout>PerWorkflow.TriggerSubscriptionTimeout]:::time
        PerWorkflow.WASMMemoryLimit{{PerWorkflow.WASMMemoryLimit}}:::bound
        PerWorkflow.WASMTableElementsLimit{{PerWorkflow.WASMTableElementsLimit}}:::bound
        PerWorkflow.TriggerRegistrationsTimeout>PerWorkflow.TriggerRegistrationsTimeout]:::time
        PerWorkflow.TriggerSubscriptionLimit{{PerWorkflow.TriggerSubscriptionLimit}}:::bound
        
        PerWorkflow.TriggerSubscriptionTimeout-->PerWorkflow.WASMMemoryLimit-->PerWorkflow.WASMTableElementsLimit-->PerWorkflow.TriggerSubscriptionLimit-->PerWorkflow.TriggerRegistrationsTimeout
    end

    subgraph triggers
        direction TB

        subgraph PerWorkflow.CRONTrigger
            PerWorkflow.CRONTrigger.FastestScheduleInterval>FastestScheduleInterval]:::time
        end
        subgraph PerWorkflow.HTTPTrigger
            PerWorkflow.HTTPTrigger.RateLimit[\RateLimit/]:::rate
        end
        subgraph PerWorkflow.LogTrigger
            direction LR

            PerWorkflow.LogTrigger.EventRateLimit[\EventRateLimit/]:::rate
            PerWorkflow.LogTrigger.EventSizeLimit{{EventSizeLimit}}:::bound
            PerWorkflow.LogTrigger.FilterAddressLimit{{FilterAddressLimit}}:::bound
            PerWorkflow.LogTrigger.FilterTopicsPerSlotLimit{{FilterTopicsPerSlotLimit}}:::bound
        end
        subgraph EVMLogTriggerCapability[EVM log trigger capability startup]
            PerOrg.BaseTriggerRetransmitEnabled[/PerOrg.BaseTriggerRetransmitEnabled\]:::gate
            BaseTriggerRetryInterval>BaseTriggerRetryInterval]:::time
            BaseTriggerMaxRetries{{BaseTriggerMaxRetries}}:::bound
            BaseTriggerPruneAge>BaseTriggerPruneAge]:::time
            BaseTriggerMaxSendsPerTick{{BaseTriggerMaxSendsPerTick}}:::bound
        end
    end

    subgraph Engine.handleAllTriggerEvents
        PerWorkflow.TriggerEventQueueLimit[[PerWorkflow.TriggerEventQueueLimit]]:::queue
        PerWorkflow.TriggerEventQueueTimeout>PerWorkflow.TriggerEventQueueTimeout]:::time
        
        subgraph multiExecutionConcurrencyLimiter
            WorkflowExecutionConcurrencyLimit([WorkflowExecutionConcurrencyLimit]):::resource
            PerOrg.WorkflowExecutionConcurrencyLimit([PerOrg.WorkflowExecutionConcurrencyLimit]):::resource
            PerOwner.WorkflowExecutionConcurrencyLimit([PerOwner.WorkflowExecutionConcurrencyLimit]):::resource
            PerWorkflow.ExecutionConcurrencyLimit([PerWorkflow.ExecutionConcurrencyLimit]):::resource
            WorkflowExecutionConcurrencyLimit-->PerOrg.WorkflowExecutionConcurrencyLimit-->PerOwner.WorkflowExecutionConcurrencyLimit-->PerWorkflow.ExecutionConcurrencyLimit
        end

        PerWorkflow.TriggerEventQueueLimit-->PerWorkflow.TriggerEventQueueTimeout-->multiExecutionConcurrencyLimiter
    end

    subgraph Engine.startExecution
        direction TB
    
        subgraph logs
            PerWorkflow.LogLineLimit{{PerWorkflow.LogLineLimit}}:::bound
            PerWorkflow.LogEventLimit{{PerWorkflow.LogEventLimit}}:::bound
        end

        subgraph metrics
            direction TB
            PerWorkflow.UserMetricEnabled[/PerWorkflow.UserMetricEnabled\]:::gate
            PerWorkflow.UserMetricPayloadLimit{{PerWorkflow.UserMetricPayloadLimit}}:::bound
            PerWorkflow.UserMetricNameLengthLimit{{PerWorkflow.UserMetricNameLengthLimit}}:::bound
            PerWorkflow.UserMetricLabelsPerMetric{{PerWorkflow.UserMetricLabelsPerMetric}}:::bound
            PerWorkflow.UserMetricLabelValueLength{{PerWorkflow.UserMetricLabelValueLength}}:::bound

            PerWorkflow.UserMetricEnabled-->PerWorkflow.UserMetricPayloadLimit-->PerWorkflow.UserMetricNameLengthLimit-->PerWorkflow.UserMetricLabelsPerMetric-->PerWorkflow.UserMetricLabelValueLength
        end
        
        PerWorkflow.ExecutionTimeout>PerWorkflow.ExecutionTimeout]:::time
        PerWorkflow.ExecutionResponseLimit{{PerWorkflow.ExecutionResponseLimit}}:::bound
        PerWorkflow.ExecutionResponseLimitEnforced[/PerWorkflow.ExecutionResponseLimitEnforced\]:::gate
        PerWorkflow.ExecutionTimestampsEnabled[/PerWorkflow.ExecutionTimestampsEnabled\]:::gate
        PerWorkflow.FeatureHTTPTriggerNewExecutionIDsActivePeriod[/PerWorkflow.FeatureHTTPTriggerNewExecutionIDsActivePeriod\]:::gate
        PerWorkflow.FeatureChainCapabilityHashBasedOCRActivePeriod[/PerWorkflow.FeatureChainCapabilityHashBasedOCRActivePeriod\]:::gate
        PerWorkflow.FeatureEVMWriteReportL1FeeActivePeriod[/PerWorkflow.FeatureEVMWriteReportL1FeeActivePeriod\]:::gate
        PerWorkflow.FeatureAptosWriteReportBlockTimestampActivePeriod[/PerWorkflow.FeatureAptosWriteReportBlockTimestampActivePeriod\]:::gate
        PerWorkflow.FeatureEVMWriteReportBlockTimestampActivePeriod[/PerWorkflow.FeatureEVMWriteReportBlockTimestampActivePeriod\]:::gate
        PerWorkflow.FeatureRequestHashIncludeWorkflowTagActivePeriod[/PerWorkflow.FeatureRequestHashIncludeWorkflowTagActivePeriod\]:::gate
        PerWorkflow.FeatureWorkflowTagBackfillActivePeriod[/PerWorkflow.FeatureWorkflowTagBackfillActivePeriod\]:::gate
        PerWorkflow.FeatureConsensusStricterMedianQuorumActivePeriod[/PerWorkflow.FeatureConsensusStricterMedianQuorumActivePeriod\]:::gate
        PerWorkflow.FeatureConsensusIncludeAllTimestampsActivePeriod[/PerWorkflow.FeatureConsensusIncludeAllTimestampsActivePeriod\]:::gate
        PerWorkflow.FeatureVaultGetSecretsDirectlyActivePeriod[/PerWorkflow.FeatureVaultGetSecretsDirectlyActivePeriod\]:::gate
        PerWorkflow.FeatureExecutionMetadataActivePeriod[/PerWorkflow.FeatureExecutionMetadataActivePeriod\]:::gate
        PerWorkflow.FeatureConfidentialWorkflowEventMetadataActivePeriod[/PerWorkflow.FeatureConfidentialWorkflowEventMetadataActivePeriod\]:::gate

        PerWorkflow.ExecutionTimestampsEnabled-->PerWorkflow.ExecutionTimeout-->PerWorkflow.ExecutionResponseLimit-->PerWorkflow.ExecutionResponseLimitEnforced
    end
        
    subgraph ExecutionHelper.GetSecrets
        PerWorkflow.SecretsConcurrencyLimit([PerWorkflow.SecretsConcurrencyLimit]):::resource
    end
    subgraph ExecutionHelper.CallCapability
        PerWorkflow.ChainAllowed[/PerWorkflow.ChainAllowed\]:::gate
        PerWorkflow.CapabilityConcurrencyLimit([PerWorkflow.CapabilityConcurrencyLimit]):::resource
        PerWorkflow.CapabilityCallTimeout>PerWorkflow.CapabilityCallTimeout]:::time
        
        PerWorkflow.ChainAllowed-->PerWorkflow.CapabilityConcurrencyLimit-->PerWorkflow.CapabilityCallTimeout
    end
    
    subgraph actions
        direction TB
        
        subgraph PerWorkflow.ChainWrite
            direction LR

            PerWorkflow.ChainWrite.TargetsLimit{{TargetsLimit}}:::bound
            PerWorkflow.ChainWrite.ReportSizeLimit{{ReportSizeLimit}}:::bound

            subgraph EVM
                direction LR
                PerWorkflow.ChainWrite.EVM.ReportSizeLimit{{ReportSizeLimit}}:::bound
                PerWorkflow.ChainWrite.EVM.GasLimit{{GasLimit}}:::bound
%%                PerWorkflow.ChainWrite.EVM.TransactionGasLimit - Deprecated
            end
            subgraph Solana
                direction LR
                PerWorkflow.ChainWrite.Solana.ReportSizeLimit{{ReportSizeLimit}}:::bound
                PerWorkflow.ChainWrite.Solana.GasLimit{{GasLimit}}:::bound
            end
            subgraph Aptos
                direction LR
                PerWorkflow.ChainWrite.Aptos.ReportSizeLimit{{ReportSizeLimit}}:::bound
                PerWorkflow.ChainWrite.Aptos.GasLimit{{GasLimit}}:::bound
            end
            subgraph Stellar
                direction LR
                PerWorkflow.ChainWrite.Stellar.ReportSizeLimit{{ReportSizeLimit}}:::bound
                PerWorkflow.ChainWrite.Stellar.MaxResourceFee{{MaxResourceFee}}:::bound
            end
        end
        subgraph PerWorkflow.ChainRead
            direction LR
            PerWorkflow.ChainRead.CallLimit{{CallLimit}}:::bound
            PerWorkflow.ChainRead.LogQueryBlockLimit{{LogQueryBlockLimit}}:::bound
            PerWorkflow.ChainRead.PayloadSizeLimit{{PayloadSizeLimit}}:::bound
            subgraph SolanaRead
                PerWorkflow.ChainRead.Solana.BatchItemLimit{{BatchItemLimit}}:::bound
                PerWorkflow.ChainRead.Solana.PayloadSizeLimit{{PayloadSizeLimit}}:::bound
            end
        end
        subgraph PerWorkflow.Consensus
            PerWorkflow.Consensus.ObservationSizeLimit{{ObservationSizeLimit}}:::bound
            PerWorkflow.Consensus.CallLimit{{CallLimit}}:::bound
        end
        subgraph PerWorkflow.HTTPAction
            direction LR

            PerWorkflow.HTTPAction.CallLimit{{CallLimit}}:::bound
            PerWorkflow.HTTPAction.CacheAgeLimit{{CacheAgeLimit}}:::bound
            PerWorkflow.HTTPAction.ConnectionTimeout{{ConnectionTimeout}}:::bound
            PerWorkflow.HTTPAction.RequestSizeLimit{{RequestSizeLimit}}:::bound
            PerWorkflow.HTTPAction.ResponseSizeLimit{{ResponseSizeLimit}}:::bound
            PerWorkflow.HTTPAction.GatewayProxyDonID{{GatewayProxyDonID}}
        end
        subgraph PerWorkflow.ConfidentialHTTP
            direction LR

            PerWorkflow.ConfidentialHTTP.CallLimit{{CallLimit}}:::bound
            PerWorkflow.ConfidentialHTTP.ConnectionTimeout{{ConnectionTimeout}}:::bound
            PerWorkflow.ConfidentialHTTP.RequestSizeLimit{{RequestSizeLimit}}:::bound
            PerWorkflow.ConfidentialHTTP.ResponseSizeLimit{{ResponseSizeLimit}}:::bound
        end
        subgraph PerWorkflow.ConfidentialWorkflows
            PerWorkflow.ConfidentialWorkflows.Enabled[/Enabled\]:::gate
        end
        subgraph PerWorkflow.Secrets
            PerWorkflow.Secrets.CallLimit{{CallLimit}}:::bound
        end
        subgraph PerWorkflow.DONTime
            PerWorkflow.DONTime.RequestTimeout{{RequestTimeout}}:::time
        end
        subgraph PerOrg.HTTPAction
            PerOrg.HTTPAction.MtlsRateLimit{{PerOrg.HTTPAction.MtlsRateLimit}}:::bound
        end
    end
    subgraph vault
        VaultCiphertextSizeLimit{{VaultCiphertextSizeLimit}}:::bound
        VaultShareSizeLimit{{VaultShareSizeLimit}}:::bound
        VaultIdentifierKeySizeLimit{{VaultIdentifierKeySizeLimit}}:::bound
        VaultIdentifierOwnerSizeLimit{{VaultIdentifierOwnerSizeLimit}}:::bound
        VaultIdentifierNamespaceSizeLimit{{VaultIdentifierNamespaceSizeLimit}}:::bound
        VaultPluginBatchSizeLimit{{VaultPluginBatchSizeLimit}}:::bound
        VaultRequestBatchSizeLimit{{VaultRequestBatchSizeLimit}}:::bound
        VaultPendingQueueWriteSizeLimit{{VaultPendingQueueWriteSizeLimit}}:::bound
        VaultMaxQuerySizeLimit{{VaultMaxQuerySizeLimit}}:::bound
        VaultMaxObservationSizeLimit{{VaultMaxObservationSizeLimit}}:::bound
        VaultMaxReportsPlusPrecursorSizeLimit{{VaultMaxReportsPlusPrecursorSizeLimit}}:::bound
        VaultMaxReportSizeLimit{{VaultMaxReportSizeLimit}}:::bound
        VaultMaxReportCount{{VaultMaxReportCount}}:::bound
        VaultMaxKeyValueModifiedKeysPlusValuesSizeLimit{{VaultMaxKeyValueModifiedKeysPlusValuesSizeLimit}}:::bound
        VaultMaxKeyValueModifiedKeys{{VaultMaxKeyValueModifiedKeys}}:::bound
        VaultMaxBlobPayloadSizeLimit{{VaultMaxBlobPayloadSizeLimit}}:::bound
        VaultMaxPerOracleUnexpiredBlobCumulativePayloadSizeLimit{{VaultMaxPerOracleUnexpiredBlobCumulativePayloadSizeLimit}}:::bound
        VaultMaxPerOracleUnexpiredBlobCount{{VaultMaxPerOracleUnexpiredBlobCount}}:::bound
        MissingRequestRecoveryEnabled{{MissingRequestRecoveryEnabled}}:::bound
        PerOwner.VaultCiphertextSizeLimit{{PerOwner.VaultCiphertextSizeLimit}}:::bound
        PerOwner.VaultSecretsLimit{{PerOwner.VaultSecretsLimit}}:::bound
    end

    subgraph ConfidentialCompute[Confidential Compute executor]
        ConfidentialCompute.GlobalRate[\ConfidentialCompute.GlobalRate/]:::rate
        PerOwner.ConfidentialCompute.Rate[\PerOwner.ConfidentialCompute.Rate/]:::rate
        ConfidentialCompute.MaxRetries{{ConfidentialCompute.MaxRetries}}:::bound
        ConfidentialCompute.RetryBackoff>ConfidentialCompute.RetryBackoff]:::time
        ConfidentialCompute.SecretsCacheEnabled[/ConfidentialCompute.SecretsCacheEnabled\]:::gate
        ConfidentialCompute.EnclaveRequestTimeout>ConfidentialCompute.EnclaveRequestTimeout]:::time
        ConfidentialCompute.PublicKeyRequestTimeout>ConfidentialCompute.PublicKeyRequestTimeout]:::time
        ConfidentialCompute.ConfidentialHTTPVaultGetSecretsDirectlyActivePeriod[/ConfidentialCompute.ConfidentialHTTPVaultGetSecretsDirectlyActivePeriod\]:::gate
        ConfidentialCompute.InsecureSkipTLSVerify[/ConfidentialCompute.InsecureSkipTLSVerify\]:::gate
        ConfidentialCompute.EnclaveRefreshInterval>ConfidentialCompute.EnclaveRefreshInterval]:::time
        ConfidentialCompute.PublicKeyRetriesMax{{ConfidentialCompute.PublicKeyRetriesMax}}:::bound
        ConfidentialCompute.PublicKeyRetriesBackoff>ConfidentialCompute.PublicKeyRetriesBackoff:::time
%%      Per-capability overrides: each capability resolves its own group first and
%%      falls back to the shared field above when unset.
        subgraph ConfidentialCompute.HTTP
            ConfidentialCompute.HTTP.GlobalRate[\GlobalRate/]:::rate
            PerOwner.ConfidentialCompute.HTTP.Rate[\PerOwner.ConfidentialCompute.HTTP.Rate/]:::rate
            ConfidentialCompute.HTTP.MaxRetries{{ConfidentialCompute.HTTP.MaxRetries}}:::bound
            ConfidentialCompute.HTTP.RetryBackoff>ConfidentialCompute.HTTP.RetryBackoff]:::time
            ConfidentialCompute.HTTP.SecretsCacheEnabled[/ConfidentialCompute.HTTP.SecretsCacheEnabled\]:::gate
            ConfidentialCompute.HTTP.EnclaveRequestTimeout>ConfidentialCompute.HTTP.EnclaveRequestTimeout]:::time
            ConfidentialCompute.HTTP.PublicKeyRequestTimeout>ConfidentialCompute.HTTP.PublicKeyRequestTimeout]:::time
            ConfidentialCompute.HTTP.PublicKeyRetriesMax{{ConfidentialCompute.HTTP.PublicKeyRetriesMax}}:::bound
            ConfidentialCompute.HTTP.PublicKeyRetriesBackoff>ConfidentialCompute.HTTP.PublicKeyRetriesBackoff]:::time
            ConfidentialCompute.HTTP.EnclaveRefreshInterval>ConfidentialCompute.HTTP.EnclaveRefreshInterval]:::time
            ConfidentialCompute.HTTP.PublicKeyCache.Enabled[/Enabled\]:::gate
            ConfidentialCompute.HTTP.PublicKeyCache.TTL>TTL]:::time
            ConfidentialCompute.HTTP.PublicKeyCache.MaxTTL>MaxTTL]:::time
            ConfidentialCompute.HTTP.PublicKeyCache.CleanupInterval>CleanupInterval]:::time
            ConfidentialCompute.HTTP.PublicKeyCache.TTLBufferPercent{{TTLBufferPercent}}:::bound
            ConfidentialCompute.HTTP.PublicKeyCache.ProactiveRefreshEnabled[/ProactiveRefreshEnabled\]:::gate
            ConfidentialCompute.HTTP.PublicKeyCache.RefreshIntervalPercent{{RefreshIntervalPercent}}:::bound
            ConfidentialCompute.HTTP.PublicKeyCache.MinRefreshInterval>MinRefreshInterval]:::time
            ConfidentialCompute.HTTP.PublicKeyCache.RefreshTimeout>RefreshTimeout]:::time
            ConfidentialCompute.HTTP.Session.PersistenceEnabled[/PersistenceEnabled\]:::gate
            ConfidentialCompute.HTTP.Session.HeaderName{{HeaderName}}:::bound
        end
        subgraph ConfidentialCompute.Workflows
            ConfidentialCompute.Workflows.GlobalRate[\GlobalRate/]:::rate
            PerOwner.ConfidentialCompute.Workflows.Rate[\PerOwner.ConfidentialCompute.Workflows.Rate/]:::rate
            ConfidentialCompute.Workflows.MaxRetries{{ConfidentialCompute.Workflows.MaxRetries}}:::bound
            ConfidentialCompute.Workflows.RetryBackoff>ConfidentialCompute.Workflows.RetryBackoff]:::time
            ConfidentialCompute.Workflows.SecretsCacheEnabled[/ConfidentialCompute.Workflows.SecretsCacheEnabled\]:::gate
            ConfidentialCompute.Workflows.EnclaveRequestTimeout>ConfidentialCompute.Workflows.EnclaveRequestTimeout]:::time
            ConfidentialCompute.Workflows.PublicKeyRequestTimeout>ConfidentialCompute.Workflows.PublicKeyRequestTimeout]:::time
            ConfidentialCompute.Workflows.PublicKeyRetriesMax{{ConfidentialCompute.Workflows.PublicKeyRetriesMax}}:::bound
            ConfidentialCompute.Workflows.PublicKeyRetriesBackoff>ConfidentialCompute.Workflows.PublicKeyRetriesBackoff]:::time
            ConfidentialCompute.Workflows.EnclaveRefreshInterval>ConfidentialCompute.Workflows.EnclaveRefreshInterval]:::time
            ConfidentialCompute.Workflows.PublicKeyCache.Enabled[/Enabled\]:::gate
            ConfidentialCompute.Workflows.PublicKeyCache.TTL>TTL]:::time
            ConfidentialCompute.Workflows.PublicKeyCache.MaxTTL>MaxTTL]:::time
            ConfidentialCompute.Workflows.PublicKeyCache.CleanupInterval>CleanupInterval]:::time
            ConfidentialCompute.Workflows.PublicKeyCache.TTLBufferPercent{{TTLBufferPercent}}:::bound
            ConfidentialCompute.Workflows.PublicKeyCache.ProactiveRefreshEnabled[/ProactiveRefreshEnabled\]:::gate
            ConfidentialCompute.Workflows.PublicKeyCache.RefreshIntervalPercent{{RefreshIntervalPercent}}:::bound
            ConfidentialCompute.Workflows.PublicKeyCache.MinRefreshInterval>MinRefreshInterval]:::time
            ConfidentialCompute.Workflows.PublicKeyCache.RefreshTimeout>RefreshTimeout]:::time
            ConfidentialCompute.Workflows.Session.PersistenceEnabled[/PersistenceEnabled\]:::gate
            ConfidentialCompute.Workflows.Session.HeaderName{{HeaderName}}:::bound
        end
        subgraph ConfidentialCompute.PublicKeyCache
            ConfidentialCompute.PublicKeyCache.Enabled[/Enabled\]:::gate
            ConfidentialCompute.PublicKeyCache.TTL>TTL]:::time
            ConfidentialCompute.PublicKeyCache.MaxTTL>MaxTTL]:::time
            ConfidentialCompute.PublicKeyCache.CleanupInterval>CleanupInterval]:::time
            ConfidentialCompute.PublicKeyCache.TTLBufferPercent{{TTLBufferPercent}}:::bound
            ConfidentialCompute.PublicKeyCache.ProactiveRefreshEnabled[/ProactiveRefreshEnabled\]:::gate
            ConfidentialCompute.PublicKeyCache.RefreshIntervalPercent{{RefreshIntervalPercent}}:::bound
            ConfidentialCompute.PublicKeyCache.MinRefreshInterval>MinRefreshInterval]:::time
            ConfidentialCompute.PublicKeyCache.RefreshTimeout>RefreshTimeout]:::time
        end
        subgraph ConfidentialCompute.Session
            ConfidentialCompute.Session.PersistenceEnabled[/PersistenceEnabled\]:::gate
            ConfidentialCompute.Session.HeaderName{{HeaderName}}:::bound
        end
    end

    subgraph HandleGatewayMessage[EnclaveRelayHandler.HandleGatewayMessage]
%%      enclave → gateway → relay DON node. The server side of the exchange the
%%      executor's ConfidentialCompute.EnclaveRequestTimeout bounds, so it is a
%%      separate entry point rather than part of the executor subgraph above.
        ConfidentialCompute.ConfidentialRelayHandlerTimeout>ConfidentialCompute.ConfidentialRelayHandlerTimeout]:::time
%%      The completed-response memo: an enclave retry (re-fan-out after a gateway
%%      rotation or timeout) is served from here instead of re-executing.
        subgraph ConfidentialCompute.RelayResponseCache
            ConfidentialCompute.RelayResponseCache.TTL>TTL]:::time
            ConfidentialCompute.RelayResponseCache.CleanupInterval>CleanupInterval]:::time
        end
    end

    handleRequest-->Store.FetchWorkflowArtifacts-->host.NewModule-->Engine.init-->Engine.runTriggerSubscriptionPhase-->triggers-->Engine.handleAllTriggerEvents-->Engine.startExecution
    Engine.startExecution-->ExecutionHelper.CallCapability-->actions
    Engine.startExecution-->PerWorkflow.SecretsConcurrencyLimit-->vault

%%  DON nodes → gateway is a separate entry point, not connected to the trigger/execution chain above
    HandleNodeMessage

%%  enclave → gateway → relay DON node is likewise its own entry point
    HandleGatewayMessage

%%  DON peer → DON peer is likewise its own entry point
    handleMessage

%%  the trigger coordinator's reader is likewise its own entry point
    CentralTriggerQueue.Put

%%  the central trigger queue's drainer is likewise its own entry point
    CentralTriggerQueue.Drain

%% TODO placating test for now since this flowchart no longer renders
    DonTimeSequencedTimestampsActivePeriod
    ConsensusQueueExpirationGraceInterval
    FeatureConsensusQueueKVDrainActivePeriod

%%  standard capabilities job startup is likewise its own entry point
    standardcapabilities.Delegate.NewServices

    classDef bound stroke:#f00
    classDef gate stroke:#0f0
    classDef queue stroke:#00f
    classDef rate stroke:#ff0
    classDef resource stroke:#f0f
    classDef time stroke:#0ff
    classDef setting stroke:#999,fill:#f5f5f5
```
