package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	bactypes "github.com/aws/aws-sdk-go-v2/service/bedrockagentcorecontrol/types"
	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/int32validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int32default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-provider-awsex/internal/conns"
	"github.com/hashicorp/terraform-provider-awsex/internal/provider/bedrockagentcore"
)

const (
	harnessHooksMax                   = 20
	harnessHookLambdaDefaultTimeout   = 60
	harnessHookLambdaDefaultFailure   = string(bactypes.HarnessHookFailureModeDeny)
	harnessHooksDefaultOperationLimit = 10 * time.Minute
)

var (
	_ resource.Resource                   = &BedrockAgentCoreHarnessHooksResource{}
	_ resource.ResourceWithImportState    = &BedrockAgentCoreHarnessHooksResource{}
	_ resource.ResourceWithValidateConfig = &BedrockAgentCoreHarnessHooksResource{}
)

type BedrockAgentCoreHarnessHooksResource struct {
	client *conns.Client
}

func NewBedrockAgentCoreHarnessHooksResource() resource.Resource {
	return &BedrockAgentCoreHarnessHooksResource{}
}

type BedrockAgentCoreHarnessHooksModel struct {
	Id        types.String       `tfsdk:"id"`
	HarnessId types.String       `tfsdk:"harness_id"`
	Hooks     []harnessHookModel `tfsdk:"hook"`
	Timeouts  timeouts.Value     `tfsdk:"timeouts"`
}

// Every nested block is a list of at most one, because a single nested block
// requires its required attributes even when the block is left out.
type harnessHookModel struct {
	BeforeInvocation []harnessHookConfigModel `tfsdk:"before_invocation"`
	BeforeToolCall   []harnessHookConfigModel `tfsdk:"before_tool_call"`
	AfterToolCall    []harnessHookConfigModel `tfsdk:"after_tool_call"`
	AfterInvocation  []harnessHookConfigModel `tfsdk:"after_invocation"`
}

type harnessHookConfigModel struct {
	Name   types.String             `tfsdk:"name"`
	Target []harnessHookTargetModel `tfsdk:"target"`
}

type harnessHookTargetModel struct {
	Lambda      []harnessHookLambdaTargetModel `tfsdk:"lambda"`
	Sns         []harnessHookArnTargetModel    `tfsdk:"sns"`
	EventBridge []harnessHookArnTargetModel    `tfsdk:"event_bridge"`
}

type harnessHookLambdaTargetModel struct {
	Arn            types.String `tfsdk:"arn"`
	TimeoutSeconds types.Int32  `tfsdk:"timeout_seconds"`
	FailureMode    types.String `tfsdk:"failure_mode"`
}

type harnessHookArnTargetModel struct {
	Arn types.String `tfsdk:"arn"`
}

func (r *BedrockAgentCoreHarnessHooksResource) Metadata(ctx context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_bedrockagentcore_harness_hooks"
}

func (r *BedrockAgentCoreHarnessHooksResource) Schema(ctx context.Context, request resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "Manages every lifecycle hook of an Amazon Bedrock AgentCore harness. " +
			"Hooks set on the harness outside this resource are overwritten. " +
			"Destroying this resource removes every hook from the harness. " +
			"Needs the `bedrock-agentcore:GetHarness` and `bedrock-agentcore:UpdateHarness` IAM actions.",

		Attributes: map[string]schema.Attribute{
			"harness_id": schema.StringAttribute{
				MarkdownDescription: "The ID of the harness.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"id": schema.StringAttribute{
				MarkdownDescription: "The ID of the harness.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
		Blocks: map[string]schema.Block{
			"hook": schema.ListNestedBlock{
				MarkdownDescription: "A lifecycle hook. Set exactly one of `before_invocation`, `before_tool_call`, `after_tool_call` or `after_invocation`. " +
					fmt.Sprintf("A harness holds up to %d hooks.", harnessHooksMax),
				Validators: []validator.List{
					listvalidator.SizeAtMost(harnessHooksMax),
				},
				NestedObject: schema.NestedBlockObject{
					Blocks: map[string]schema.Block{
						"before_invocation": harnessHookBlock("Runs before an invocation begins."),
						"before_tool_call":  harnessHookBlock("Runs before the agent calls a tool."),
						"after_tool_call":   harnessHookBlock("Runs after a tool call completes."),
						"after_invocation":  harnessHookBlock("Runs after an invocation completes."),
					},
				},
			},
			"timeouts": timeouts.Block(ctx, timeouts.Opts{
				Create: true,
				Update: true,
				Delete: true,
			}),
		},
	}
}

func harnessHookBlock(description string) schema.Block {
	arnTarget := func(description, arnDescription string) schema.Block {
		return schema.ListNestedBlock{
			MarkdownDescription: description,
			Validators:          []validator.List{listvalidator.SizeAtMost(1)},
			NestedObject: schema.NestedBlockObject{
				Attributes: map[string]schema.Attribute{
					"arn": schema.StringAttribute{
						MarkdownDescription: arnDescription,
						Required:            true,
					},
				},
			},
		}
	}

	return schema.ListNestedBlock{
		MarkdownDescription: description,
		Validators:          []validator.List{listvalidator.SizeAtMost(1)},
		NestedObject: schema.NestedBlockObject{
			Attributes: map[string]schema.Attribute{
				"name": schema.StringAttribute{
					MarkdownDescription: "The name of the hook. Must be unique within the harness.",
					Required:            true,
					Validators: []validator.String{
						stringvalidator.LengthAtLeast(1),
					},
				},
			},
			Blocks: map[string]schema.Block{
				"target": schema.ListNestedBlock{
					MarkdownDescription: "The target that receives the hook event. Set exactly one of `lambda`, `sns` or `event_bridge`.",
					Validators:          []validator.List{listvalidator.SizeAtMost(1)},
					NestedObject: schema.NestedBlockObject{
						Blocks: map[string]schema.Block{
							"lambda": schema.ListNestedBlock{
								MarkdownDescription: "A Lambda function. Its response can allow or deny the invocation or tool call.",
								Validators:          []validator.List{listvalidator.SizeAtMost(1)},
								NestedObject: schema.NestedBlockObject{
									Attributes: map[string]schema.Attribute{
										"arn": schema.StringAttribute{
											MarkdownDescription: "The ARN of the Lambda function.",
											Required:            true,
										},
										"timeout_seconds": schema.Int32Attribute{
											MarkdownDescription: fmt.Sprintf("The number of seconds to wait for the Lambda function, from 1 to 900. Defaults to `%d`.", harnessHookLambdaDefaultTimeout),
											Optional:            true,
											Computed:            true,
											Default:             int32default.StaticInt32(harnessHookLambdaDefaultTimeout),
											Validators: []validator.Int32{
												int32validator.Between(1, 900),
											},
										},
										"failure_mode": schema.StringAttribute{
											MarkdownDescription: fmt.Sprintf("What happens when the Lambda function times out, fails or returns an invalid response: `allow` or `deny`. Defaults to `%s`.", harnessHookLambdaDefaultFailure),
											Optional:            true,
											Computed:            true,
											Default:             stringdefault.StaticString(harnessHookLambdaDefaultFailure),
											Validators: []validator.String{
												stringvalidator.OneOf(
													string(bactypes.HarnessHookFailureModeAllow),
													string(bactypes.HarnessHookFailureModeDeny),
												),
											},
										},
									},
								},
							},
							"sns":          arnTarget("An SNS topic. Notification only.", "The ARN of the SNS topic."),
							"event_bridge": arnTarget("An EventBridge event bus. Notification only.", "The ARN of the EventBridge event bus."),
						},
					},
				},
			},
		},
	}
}

func (r *BedrockAgentCoreHarnessHooksResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*conns.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *conns.Client, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}

	r.client = client
}

func (r *BedrockAgentCoreHarnessHooksResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var list types.List
	response.Diagnostics.Append(request.Config.GetAttribute(ctx, path.Root("hook"), &list)...)
	if response.Diagnostics.HasError() || list.IsNull() || list.IsUnknown() {
		return
	}
	var hooks []harnessHookModel
	response.Diagnostics.Append(list.ElementsAs(ctx, &hooks, false)...)
	if response.Diagnostics.HasError() {
		return
	}

	names := map[string]int{}
	for i, hook := range hooks {
		hookPath := path.Root("hook").AtListIndex(i)
		kind, cfg, count := hook.kind()
		if count != 1 {
			response.Diagnostics.AddAttributeError(hookPath, "Invalid hook",
				fmt.Sprintf("Exactly one of before_invocation, before_tool_call, after_tool_call or after_invocation must be set, got %d.", count))
			continue
		}
		cfgPath := hookPath.AtName(kind).AtListIndex(0)

		targets := 0
		for _, target := range cfg.Target {
			targets += len(target.Lambda) + len(target.Sns) + len(target.EventBridge)
		}
		if len(cfg.Target) != 1 || targets != 1 {
			response.Diagnostics.AddAttributeError(cfgPath.AtName("target"), "Invalid hook target",
				fmt.Sprintf("Exactly one target block with exactly one of lambda, sns or event_bridge must be set, got %d.", targets))
		}

		if cfg.Name.IsNull() || cfg.Name.IsUnknown() {
			continue
		}
		name := cfg.Name.ValueString()
		if first, ok := names[name]; ok {
			response.Diagnostics.AddAttributeError(cfgPath.AtName("name"), "Duplicate hook name",
				fmt.Sprintf("Hook name %q is already used by hook %d. Names must be unique within the harness.", name, first))
			continue
		}
		names[name] = i
	}
}

func (r *BedrockAgentCoreHarnessHooksResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	var data BedrockAgentCoreHarnessHooksModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &data)...)
	if response.Diagnostics.HasError() {
		return
	}
	timeout, diags := data.Timeouts.Create(ctx, harnessHooksDefaultOperationLimit)
	response.Diagnostics.Append(diags...)
	if response.Diagnostics.HasError() {
		return
	}

	response.Diagnostics.Append(r.put(ctx, &data, timeout)...)
	if response.Diagnostics.HasError() {
		return
	}
	response.Diagnostics.Append(response.State.Set(ctx, &data)...)
}

func (r *BedrockAgentCoreHarnessHooksResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	var data BedrockAgentCoreHarnessHooksModel
	response.Diagnostics.Append(request.State.Get(ctx, &data)...)
	if response.Diagnostics.HasError() {
		return
	}

	harness, diags := bedrockagentcore.FindHarness(ctx, r.client, data.HarnessId.ValueString())
	response.Diagnostics.Append(diags...)
	if response.Diagnostics.HasError() {
		return
	}
	if harness == nil {
		response.State.RemoveResource(ctx)
		return
	}

	data.setHarness(harness)
	response.Diagnostics.Append(response.State.Set(ctx, &data)...)
}

func (r *BedrockAgentCoreHarnessHooksResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	var data BedrockAgentCoreHarnessHooksModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &data)...)
	if response.Diagnostics.HasError() {
		return
	}
	timeout, diags := data.Timeouts.Update(ctx, harnessHooksDefaultOperationLimit)
	response.Diagnostics.Append(diags...)
	if response.Diagnostics.HasError() {
		return
	}

	response.Diagnostics.Append(r.put(ctx, &data, timeout)...)
	if response.Diagnostics.HasError() {
		return
	}
	response.Diagnostics.Append(response.State.Set(ctx, &data)...)
}

func (r *BedrockAgentCoreHarnessHooksResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	var data BedrockAgentCoreHarnessHooksModel
	response.Diagnostics.Append(request.State.Get(ctx, &data)...)
	if response.Diagnostics.HasError() {
		return
	}
	timeout, diags := data.Timeouts.Delete(ctx, harnessHooksDefaultOperationLimit)
	response.Diagnostics.Append(diags...)
	if response.Diagnostics.HasError() {
		return
	}

	harnessId := data.HarnessId.ValueString()
	harness, diags := bedrockagentcore.FindHarness(ctx, r.client, harnessId)
	response.Diagnostics.Append(diags...)
	if response.Diagnostics.HasError() {
		return
	}
	// The hooks go away with the harness.
	if harness == nil || harness.Status == bactypes.HarnessStatusDeleting {
		return
	}

	_, diags = bedrockagentcore.PutHarnessHooks(ctx, r.client, harnessId, nil, timeout)
	response.Diagnostics.Append(diags...)
}

func (r *BedrockAgentCoreHarnessHooksResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("harness_id"), request, response)
}

func (r *BedrockAgentCoreHarnessHooksResource) put(ctx context.Context, data *BedrockAgentCoreHarnessHooksModel, timeout time.Duration) diag.Diagnostics {
	harness, diags := bedrockagentcore.PutHarnessHooks(ctx, r.client, data.HarnessId.ValueString(), expandHarnessHooks(data.Hooks), timeout)
	if diags.HasError() {
		return diags
	}
	data.setHarness(harness)
	return diags
}

func (m *BedrockAgentCoreHarnessHooksModel) setHarness(harness *bactypes.Harness) {
	m.Id = types.StringValue(aws.ToString(harness.HarnessId))
	m.Hooks = flattenHarnessHooks(harness.Hooks)
}

// kind returns the block name and config of the first hook kind that is set, and how many are set.
func (m harnessHookModel) kind() (string, harnessHookConfigModel, int) {
	var kind string
	var cfg harnessHookConfigModel
	count := 0
	for _, candidate := range []struct {
		name string
		cfgs []harnessHookConfigModel
	}{
		{"before_invocation", m.BeforeInvocation},
		{"before_tool_call", m.BeforeToolCall},
		{"after_tool_call", m.AfterToolCall},
		{"after_invocation", m.AfterInvocation},
	} {
		if len(candidate.cfgs) > 0 && count == 0 {
			kind, cfg = candidate.name, candidate.cfgs[0]
		}
		count += len(candidate.cfgs)
	}
	return kind, cfg, count
}

func expandHarnessHooks(hooks []harnessHookModel) []bactypes.HarnessHook {
	result := make([]bactypes.HarnessHook, 0, len(hooks))
	for _, hook := range hooks {
		kind, cfg, count := hook.kind()
		if count == 0 {
			continue
		}
		name, target := cfg.Name.ValueStringPointer(), expandHarnessHookTarget(cfg.Target)
		switch kind {
		case "before_invocation":
			result = append(result, &bactypes.HarnessHookMemberBeforeInvocation{Value: bactypes.HarnessBeforeInvocationHook{Name: name, Target: target}})
		case "before_tool_call":
			result = append(result, &bactypes.HarnessHookMemberBeforeToolCall{Value: bactypes.HarnessBeforeToolCallHook{Name: name, Target: target}})
		case "after_tool_call":
			result = append(result, &bactypes.HarnessHookMemberAfterToolCall{Value: bactypes.HarnessAfterToolCallHook{Name: name, Target: target}})
		case "after_invocation":
			result = append(result, &bactypes.HarnessHookMemberAfterInvocation{Value: bactypes.HarnessAfterInvocationHook{Name: name, Target: target}})
		}
	}
	return result
}

func expandHarnessHookTarget(targets []harnessHookTargetModel) bactypes.HarnessHookTarget {
	if len(targets) == 0 {
		return nil
	}
	target := targets[0]
	switch {
	case len(target.Lambda) > 0:
		lambda := target.Lambda[0]
		return &bactypes.HarnessHookTargetMemberLambda{Value: bactypes.HarnessHookLambdaTarget{
			Arn:            lambda.Arn.ValueStringPointer(),
			TimeoutSeconds: lambda.TimeoutSeconds.ValueInt32Pointer(),
			FailureMode:    bactypes.HarnessHookFailureMode(lambda.FailureMode.ValueString()),
		}}
	case len(target.Sns) > 0:
		return &bactypes.HarnessHookTargetMemberSns{Value: bactypes.HarnessHookSnsTarget{
			Arn: target.Sns[0].Arn.ValueStringPointer(),
		}}
	case len(target.EventBridge) > 0:
		return &bactypes.HarnessHookTargetMemberEventBridge{Value: bactypes.HarnessHookEventBridgeTarget{
			Arn: target.EventBridge[0].Arn.ValueStringPointer(),
		}}
	}
	return nil
}

// flattenHarnessHooks never returns a nil list at any level, because a block that is not set is an empty list.
func flattenHarnessHooks(hooks []bactypes.HarnessHook) []harnessHookModel {
	result := make([]harnessHookModel, 0, len(hooks))
	for _, hook := range hooks {
		model := harnessHookModel{
			BeforeInvocation: []harnessHookConfigModel{},
			BeforeToolCall:   []harnessHookConfigModel{},
			AfterToolCall:    []harnessHookConfigModel{},
			AfterInvocation:  []harnessHookConfigModel{},
		}
		switch v := hook.(type) {
		case *bactypes.HarnessHookMemberBeforeInvocation:
			model.BeforeInvocation = flattenHarnessHookConfig(v.Value.Name, v.Value.Target)
		case *bactypes.HarnessHookMemberBeforeToolCall:
			model.BeforeToolCall = flattenHarnessHookConfig(v.Value.Name, v.Value.Target)
		case *bactypes.HarnessHookMemberAfterToolCall:
			model.AfterToolCall = flattenHarnessHookConfig(v.Value.Name, v.Value.Target)
		case *bactypes.HarnessHookMemberAfterInvocation:
			model.AfterInvocation = flattenHarnessHookConfig(v.Value.Name, v.Value.Target)
		}
		result = append(result, model)
	}
	return result
}

func flattenHarnessHookConfig(name *string, target bactypes.HarnessHookTarget) []harnessHookConfigModel {
	model := harnessHookTargetModel{
		Lambda:      []harnessHookLambdaTargetModel{},
		Sns:         []harnessHookArnTargetModel{},
		EventBridge: []harnessHookArnTargetModel{},
	}
	switch v := target.(type) {
	case *bactypes.HarnessHookTargetMemberLambda:
		lambda := harnessHookLambdaTargetModel{
			Arn:            types.StringPointerValue(v.Value.Arn),
			TimeoutSeconds: types.Int32Value(harnessHookLambdaDefaultTimeout),
			FailureMode:    types.StringValue(harnessHookLambdaDefaultFailure),
		}
		if v.Value.TimeoutSeconds != nil {
			lambda.TimeoutSeconds = types.Int32Value(*v.Value.TimeoutSeconds)
		}
		if v.Value.FailureMode != "" {
			lambda.FailureMode = types.StringValue(string(v.Value.FailureMode))
		}
		model.Lambda = append(model.Lambda, lambda)
	case *bactypes.HarnessHookTargetMemberSns:
		model.Sns = append(model.Sns, harnessHookArnTargetModel{Arn: types.StringPointerValue(v.Value.Arn)})
	case *bactypes.HarnessHookTargetMemberEventBridge:
		model.EventBridge = append(model.EventBridge, harnessHookArnTargetModel{Arn: types.StringPointerValue(v.Value.Arn)})
	}
	return []harnessHookConfigModel{{Name: types.StringPointerValue(name), Target: []harnessHookTargetModel{model}}}
}
