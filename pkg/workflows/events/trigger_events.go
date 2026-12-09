package events

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/smartcontractkit/chainlink-common/pkg/beholder"
	"github.com/smartcontractkit/chainlink-common/pkg/custmsg"
	"github.com/smartcontractkit/chainlink-common/pkg/durableemitter"
	workflowsevents "github.com/smartcontractkit/chainlink-protos/workflows/go/v2"
)

// Label keys for trigger events
const (
	KeyTriggerID                     = "trigger_id"
	KeyWorkflowID                    = "workflow_id"
	KeyWorkflowOwner                 = "workflow_owner"
	KeyWorkflowName                  = "workflow_name"
	KeyWorkflowExecutionID           = "workflow_execution_id"
	KeyDonID                         = "don_id"
	KeyDonVersion                    = "don_version"
	KeyOrganizationID                = "organization_id"
	KeyWorkflowRegistryChainSelector = "workflow_registry_chain_selector"
	KeyWorkflowRegistryAddress       = "workflow_registry_address"
	KeyEngineVersion                 = "engine_version"
	KeyShardIndex                    = "shard_index"
	KeyWorkflowDonID                 = "workflow_don_id"
)

// EmitTriggerExecutionStarted emits a TriggerExecutionStarted event using the provided labeler
func EmitTriggerExecutionStarted(ctx context.Context, labeler custmsg.MessageEmitter) error {
	labels := labeler.Labels()

	// Extract required fields
	triggerID, ok := labels[KeyTriggerID]
	if !ok {
		return fmt.Errorf("missing required field: %s", KeyTriggerID)
	}

	workflowID, ok := labels[KeyWorkflowID]
	if !ok {
		return fmt.Errorf("missing required field: %s", KeyWorkflowID)
	}

	workflowExecutionID, ok := labels[KeyWorkflowExecutionID]
	if !ok {
		return fmt.Errorf("missing required field: %s", KeyWorkflowExecutionID)
	}

	event := &workflowsevents.TriggerExecutionStarted{
		TriggerID:           triggerID,
		WorkflowExecutionID: workflowExecutionID,
		Workflow: &workflowsevents.WorkflowKey{
			WorkflowID:     workflowID,
			WorkflowOwner:  labels[KeyWorkflowOwner],
			WorkflowName:   labels[KeyWorkflowName],
			OrganizationID: labels[KeyOrganizationID],
		},
		Timestamp: time.Now().Format(time.RFC3339),
	}

	// creInfo lazily allocates event.CreInfo so each optional field below can
	// be set independently of whether KeyDonID was present/parseable.
	creInfo := func() *workflowsevents.CreInfo {
		if event.CreInfo == nil {
			event.CreInfo = &workflowsevents.CreInfo{}
		}
		return event.CreInfo
	}

	// Optional; downstream consumers could infer from csa public key,
	// as of now Beholder/ChiP autohydrates csa public key
	if donIDStr, exists := labels[KeyDonID]; exists {
		if donID, err := strconv.ParseInt(donIDStr, 10, 32); err == nil {
			creInfo().DonID = int32(donID)
			creInfo().DonVersion = labels[KeyDonVersion]
		}
	}

	if workflowRegistryChainSelector, exists := labels[KeyWorkflowRegistryChainSelector]; exists {
		creInfo().WorkflowRegistryChain = workflowRegistryChainSelector
	}

	if workflowRegistryAddress, exists := labels[KeyWorkflowRegistryAddress]; exists {
		creInfo().WorkflowRegistryAddress = workflowRegistryAddress
	}

	if engineVersion, exists := labels[KeyEngineVersion]; exists {
		creInfo().EngineVersion = engineVersion
	}

	if shardIndexStr, exists := labels[KeyShardIndex]; exists {
		if shardIndex, err := strconv.ParseUint(shardIndexStr, 10, 32); err == nil {
			creInfo().ShardIndex = uint32(shardIndex)
		}
	}

	if workflowDonIDStr, exists := labels[KeyWorkflowDonID]; exists {
		if workflowDonID, err := strconv.ParseInt(workflowDonIDStr, 10, 32); err == nil {
			creInfo().WorkflowDonID = int32(workflowDonID)
		}
	}

	b, err := proto.Marshal(event)
	if err != nil {
		return fmt.Errorf("failed to marshal TriggerExecutionStarted event: %w", err)
	}

	const entity = "workflows.v2.TriggerExecutionStarted"
	const schema = "workflows.v2.trigger_execution_started"
	if durableemitter.GetGlobalEmitter() != nil {
		if err := beholder.ChipIngressSink().Emit(ctx, b,
			"beholder_data_schema", schema,
			"beholder_domain", "platform",
			"beholder_entity", entity); err != nil {
			return err
		}
		return durableemitter.GlobalEmit(ctx, b,
			"beholder_data_schema", schema,
			"beholder_domain", "platform",
			"beholder_entity", entity,
			"beholderdestination", "beholder",
			"source", "platform",
			"type", entity)
	}

	if err := beholder.GetEmitter().Emit(ctx, b,
		"beholder_data_schema", schema,
		"beholder_domain", "platform",
		"beholder_entity", entity); err != nil {
		return err
	}
	return nil
}
