package bedrockagentcore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagentcorecontrol"
	bactypes "github.com/aws/aws-sdk-go-v2/service/bedrockagentcorecontrol/types"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-provider-awsex/internal/conns"
)

// PollInterval is how often the harness status is checked while it is changing.
var PollInterval = 3 * time.Second

// FindHarness returns nil without an error when the harness does not exist.
func FindHarness(ctx context.Context, client *conns.Client, harnessId string) (*bactypes.Harness, diag.Diagnostics) {
	var diags diag.Diagnostics

	harness, err := getHarness(ctx, client.BedrockAgentCoreControl(), harnessId)
	if err != nil {
		diags.AddError("Error getting AWS Bedrock AgentCore Harness", err.Error())
	}
	return harness, diags
}

// PutHarnessHooks replaces every hook on the harness with hooks and waits for the harness to be ready.
// An empty hooks removes every hook.
func PutHarnessHooks(ctx context.Context, client *conns.Client, harnessId string, hooks []bactypes.HarnessHook, timeout time.Duration) (*bactypes.Harness, diag.Diagnostics) {
	var diags diag.Diagnostics

	// A nil list is left out of the request, which keeps the existing hooks.
	if hooks == nil {
		hooks = []bactypes.HarnessHook{}
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	api := client.BedrockAgentCoreControl()

	for {
		// The harness rejects updates while another change is in flight.
		harness, err := waitHarnessSettled(ctx, api, harnessId)
		if err != nil {
			diags.AddError("Error waiting for AWS Bedrock AgentCore Harness before updating hooks", err.Error())
			return nil, diags
		}
		if harness.Status == bactypes.HarnessStatusDeleting {
			diags.AddError("Error updating AWS Bedrock AgentCore Harness hooks", fmt.Sprintf("harness %s is being deleted", harnessId))
			return nil, diags
		}

		_, err = api.UpdateHarness(ctx, &bedrockagentcorecontrol.UpdateHarnessInput{
			HarnessId: aws.String(harnessId),
			Hooks:     hooks,
		})
		if err == nil {
			break
		}
		// Another change started between the wait and the update.
		var conflict *bactypes.ConflictException
		if !errors.As(err, &conflict) {
			diags.AddError("Error updating AWS Bedrock AgentCore Harness hooks", err.Error())
			return nil, diags
		}
		tflog.Debug(ctx, "Bedrock AgentCore Harness is busy, retrying hooks update", map[string]any{"harness_id": harnessId})
		if err := sleep(ctx); err != nil {
			diags.AddError("Error updating AWS Bedrock AgentCore Harness hooks", err.Error())
			return nil, diags
		}
	}

	harness, err := waitHarnessSettled(ctx, api, harnessId)
	if err != nil {
		diags.AddError("Error waiting for AWS Bedrock AgentCore Harness hooks update", err.Error())
		return nil, diags
	}
	if harness.Status != bactypes.HarnessStatusReady {
		diags.AddError("Error updating AWS Bedrock AgentCore Harness hooks", fmt.Sprintf("harness %s finished with status %s", harnessId, harness.Status))
		return harness, diags
	}
	return harness, diags
}

// waitHarnessSettled waits until the harness is not being created or updated.
func waitHarnessSettled(ctx context.Context, api *bedrockagentcorecontrol.Client, harnessId string) (*bactypes.Harness, error) {
	for {
		harness, err := getHarness(ctx, api, harnessId)
		if err != nil {
			return nil, err
		}
		if harness == nil {
			return nil, fmt.Errorf("harness %s does not exist", harnessId)
		}
		switch harness.Status {
		case bactypes.HarnessStatusCreating, bactypes.HarnessStatusUpdating:
		default:
			return harness, nil
		}
		if err := sleep(ctx); err != nil {
			return nil, fmt.Errorf("harness %s is still %s: %w", harnessId, harness.Status, err)
		}
	}
}

func getHarness(ctx context.Context, api *bedrockagentcorecontrol.Client, harnessId string) (*bactypes.Harness, error) {
	out, err := api.GetHarness(ctx, &bedrockagentcorecontrol.GetHarnessInput{HarnessId: aws.String(harnessId)})
	if err != nil {
		var notFound *bactypes.ResourceNotFoundException
		if errors.As(err, &notFound) {
			return nil, nil
		}
		return nil, err
	}
	if out == nil {
		return nil, nil
	}
	return out.Harness, nil
}

func sleep(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(PollInterval):
		return nil
	}
}
