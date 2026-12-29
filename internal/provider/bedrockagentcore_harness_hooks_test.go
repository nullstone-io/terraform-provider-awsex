package provider

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	bactypes "github.com/aws/aws-sdk-go-v2/service/bedrockagentcorecontrol/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	testHarnessHooksAddr = "awsex_bedrockagentcore_harness_hooks.test"
	testHookLambdaArn    = "arn:aws:lambda:us-east-1:123456789012:function:hook"
	testHookSnsArn       = "arn:aws:sns:us-east-1:123456789012:hook"
	testHookBusArn       = "arn:aws:events:us-east-1:123456789012:event-bus/hook"
)

func testHarnessHooksConfig(harnessId, hooks string) string {
	return providerConfig + fmt.Sprintf(`
resource "awsex_bedrockagentcore_harness_hooks" "test" {
  harness_id = %[1]q
%[2]s
}
`, harnessId, hooks)
}

// TestAccBedrockAgentCoreHarnessHooks_mock runs the full lifecycle against an in-process
// mock, so it runs anywhere without AWS credentials or a real harness.
func TestAccBedrockAgentCoreHarnessHooks_mock(t *testing.T) {
	mock := testAccMockBedrockAgentCore(t)
	const harnessId = "mock-AbCdEf0123"
	// Create must overwrite hooks that were set outside Terraform.
	mock.addHarness(harnessId, map[string]any{
		"afterInvocation": map[string]any{"name": "stale", "target": map[string]any{"sns": map[string]any{"arn": testHookSnsArn}}},
	})

	config1 := testHarnessHooksConfig(harnessId, fmt.Sprintf(`
  hook {
    before_tool_call {
      name = "deny_builtins"
      target {
        lambda {
          arn = %[1]q
        }
      }
    }
  }

  hook {
    after_tool_call {
      name = "record_tool_result"
      target {
        sns {
          arn = %[2]q
        }
      }
    }
  }
`, testHookLambdaArn, testHookSnsArn))

	config2 := testHarnessHooksConfig(harnessId, fmt.Sprintf(`
  hook {
    before_invocation {
      name = "gate"
      target {
        lambda {
          arn             = %[1]q
          timeout_seconds = 5
          failure_mode    = "allow"
        }
      }
    }
  }

  hook {
    before_tool_call {
      name = "deny_builtins"
      target {
        lambda {
          arn = %[1]q
        }
      }
    }
  }

  hook {
    after_invocation {
      name = "record_invocation"
      target {
        event_bridge {
          arn = %[2]q
        }
      }
    }
  }
`, testHookLambdaArn, testHookBusArn))

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if got := mock.hooks(harnessId); got != "[]" {
				return fmt.Errorf("expected destroy to remove every hook, harness has %s", got)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config1,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(testHarnessHooksAddr, "id", harnessId),
					resource.TestCheckResourceAttr(testHarnessHooksAddr, "hook.#", "2"),
					resource.TestCheckResourceAttr(testHarnessHooksAddr, "hook.0.before_tool_call.0.name", "deny_builtins"),
					resource.TestCheckResourceAttr(testHarnessHooksAddr, "hook.0.before_tool_call.0.target.0.lambda.0.arn", testHookLambdaArn),
					resource.TestCheckResourceAttr(testHarnessHooksAddr, "hook.0.before_tool_call.0.target.0.lambda.0.timeout_seconds", "60"),
					resource.TestCheckResourceAttr(testHarnessHooksAddr, "hook.0.before_tool_call.0.target.0.lambda.0.failure_mode", "deny"),
					resource.TestCheckResourceAttr(testHarnessHooksAddr, "hook.1.after_tool_call.0.target.0.sns.0.arn", testHookSnsArn),
					func(*terraform.State) error {
						// Any other member would change harness settings that hashicorp/aws owns.
						if got := mock.lastUpdate(); !reflect.DeepEqual(got, []string{"clientToken", "hooks"}) {
							return fmt.Errorf("expected UpdateHarness to send only clientToken and hooks, got %v", got)
						}
						return testCheckMockHooks(mock, harnessId, []string{"beforeToolCall:deny_builtins", "afterToolCall:record_tool_result"})
					},
				),
			},
			{
				Config: config2,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(testHarnessHooksAddr, "hook.#", "3"),
					resource.TestCheckResourceAttr(testHarnessHooksAddr, "hook.0.before_invocation.0.target.0.lambda.0.timeout_seconds", "5"),
					resource.TestCheckResourceAttr(testHarnessHooksAddr, "hook.0.before_invocation.0.target.0.lambda.0.failure_mode", "allow"),
					resource.TestCheckResourceAttr(testHarnessHooksAddr, "hook.2.after_invocation.0.target.0.event_bridge.0.arn", testHookBusArn),
					func(*terraform.State) error {
						return testCheckMockHooks(mock, harnessId, []string{"beforeInvocation:gate", "beforeToolCall:deny_builtins", "afterInvocation:record_invocation"})
					},
				),
			},
			{
				ResourceName:      testHarnessHooksAddr,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Hooks changed outside Terraform show up as drift and are put back.
				PreConfig: func() { mock.setHooks(harnessId) },
				Config:    config2,
				Check: func(*terraform.State) error {
					return testCheckMockHooks(mock, harnessId, []string{"beforeInvocation:gate", "beforeToolCall:deny_builtins", "afterInvocation:record_invocation"})
				},
			},
		},
	})
}

func TestAccBedrockAgentCoreHarnessHooks_mockNoHooks(t *testing.T) {
	mock := testAccMockBedrockAgentCore(t)
	const harnessId = "mock-NoHooks000"
	mock.addHarness(harnessId, map[string]any{
		"afterInvocation": map[string]any{"name": "stale", "target": map[string]any{"sns": map[string]any{"arn": testHookSnsArn}}},
	})

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testHarnessHooksConfig(harnessId, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(testHarnessHooksAddr, "hook.#", "0"),
					func(*terraform.State) error {
						// An omitted hooks member would have kept the stale hook.
						if got := mock.hooks(harnessId); got != "[]" {
							return fmt.Errorf("expected no hooks, harness has %s", got)
						}
						return nil
					},
				),
			},
		},
	})
}

func TestAccBedrockAgentCoreHarnessHooks_mockHarnessGone(t *testing.T) {
	mock := testAccMockBedrockAgentCore(t)
	const harnessId = "mock-Gone000000"
	mock.addHarness(harnessId)

	config := testHarnessHooksConfig(harnessId, fmt.Sprintf(`
  hook {
    after_invocation {
      name = "record_invocation"
      target {
        sns {
          arn = %[1]q
        }
      }
    }
  }
`, testHookSnsArn))

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				// A deleted harness drops the resource from state instead of failing the refresh.
				PreConfig:          func() { mock.removeHarness(harnessId) },
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestAccBedrockAgentCoreHarnessHooks_mockMissingHarness(t *testing.T) {
	testAccMockBedrockAgentCore(t)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      testHarnessHooksConfig("mock-Missing0000", ""),
				ExpectError: regexp.MustCompile(`harness mock-Missing0000 does not exist`),
			},
		},
	})
}

func TestAccBedrockAgentCoreHarnessHooks_mockValidation(t *testing.T) {
	testAccMockBedrockAgentCore(t)

	block := func(name string, body ...string) string {
		return name + " {\n" + strings.Join(body, "\n") + "\n}\n"
	}
	snsTarget := block("target", block("sns", fmt.Sprintf("arn = %q", testHookSnsArn)))
	lambdaTarget := func(extra string) string {
		return block("target", block("lambda", fmt.Sprintf("arn = %q", testHookLambdaArn), extra))
	}
	sns := func(kind, name string) string {
		return block(kind, fmt.Sprintf("name = %q", name), snsTarget)
	}

	tests := map[string]struct {
		hooks string
		err   string
	}{
		"no kind":   {hooks: block("hook"), err: `Exactly one of before_invocation, before_tool_call, after_tool_call or\s+after_invocation must be set, got 0`},
		"two kinds": {hooks: block("hook", sns("before_invocation", "a"), sns("after_invocation", "b")), err: `must be set, got 2`},
		"no target": {hooks: block("hook", block("before_invocation", `name = "a"`)), err: `exactly one of lambda, sns or event_bridge\s+must\s+be set, got 0`},
		"two targets": {
			hooks: block("hook", block("before_invocation", `name = "a"`,
				block("target", block("sns", fmt.Sprintf("arn = %q", testHookSnsArn)), block("event_bridge", fmt.Sprintf("arn = %q", testHookBusArn))))),
			err: `exactly one of lambda, sns or event_bridge\s+must\s+be set, got 2`,
		},
		"duplicate":     {hooks: block("hook", sns("before_invocation", "same")) + block("hook", sns("after_invocation", "same")), err: `Hook name "same" is already used by hook 0`},
		"bad timeout":   {hooks: block("hook", block("before_invocation", `name = "a"`, lambdaTarget("timeout_seconds = 901"))), err: `timeout_seconds`},
		"bad failure":   {hooks: block("hook", block("before_invocation", `name = "a"`, lambdaTarget(`failure_mode = "ignore"`))), err: `failure_mode`},
		"missing name":  {hooks: block("hook", block("before_invocation", snsTarget)), err: `name`},
		"too many hook": {hooks: testManyHooks(21), err: `at most 20`},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { testAccPreCheck(t) },
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:      testHarnessHooksConfig("mock-Validate000", test.hooks),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(test.err),
					},
				},
			})
		})
	}
}

func testManyHooks(count int) string {
	hooks := ""
	for i := 0; i < count; i++ {
		hooks += fmt.Sprintf(`
  hook {
    after_invocation {
      name = "hook%[1]d"
      target {
        sns {
          arn = %[2]q
        }
      }
    }
  }
`, i, testHookSnsArn)
	}
	return hooks
}

// testCheckMockHooks compares the harness's hooks, as "kind:name" in order, with expected.
func testCheckMockHooks(mock *mockBedrockAgentCore, harnessId string, expected []string) error {
	var hooks []map[string]struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(mock.hooks(harnessId)), &hooks); err != nil {
		return err
	}
	got := make([]string, 0, len(hooks))
	for _, hook := range hooks {
		for kind, cfg := range hook {
			got = append(got, kind+":"+cfg.Name)
		}
	}
	if !reflect.DeepEqual(got, expected) {
		return fmt.Errorf("expected harness hooks %v, got %v", expected, got)
	}
	return nil
}

// TestAccBedrockAgentCoreHarnessHooks runs against a real harness. It replaces the hooks of
// the harness named by AWSEX_TEST_HARNESS_ID with one that publishes to the SNS topic named
// by AWSEX_TEST_HOOK_SNS_TOPIC_ARN, then removes every hook.
func TestAccBedrockAgentCoreHarnessHooks(t *testing.T) {
	testAccPreCheckLiveAws(t)
	harnessId, topicArn := os.Getenv("AWSEX_TEST_HARNESS_ID"), os.Getenv("AWSEX_TEST_HOOK_SNS_TOPIC_ARN")
	if harnessId == "" || topicArn == "" {
		t.Skip("set AWSEX_TEST_HARNESS_ID and AWSEX_TEST_HOOK_SNS_TOPIC_ARN to run against a real harness")
	}

	hook := func(kind, name string) string {
		return fmt.Sprintf(`
  hook {
    %[1]s {
      name = %[2]q
      target {
        sns {
          arn = %[3]q
        }
      }
    }
  }
`, kind, name, topicArn)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testHarnessHooksConfig(harnessId, hook("after_invocation", "awsex_acc_after_invocation")),
				Check:  resource.TestCheckResourceAttr(testHarnessHooksAddr, "hook.#", "1"),
			},
			{
				// Two hooks in a chosen order prove that the API keeps the order it is sent.
				Config: testHarnessHooksConfig(harnessId, hook("after_tool_call", "awsex_acc_after_tool_call")+hook("after_invocation", "awsex_acc_after_invocation")),
				Check:  resource.TestCheckResourceAttr(testHarnessHooksAddr, "hook.#", "2"),
			},
			{
				ResourceName:      testHarnessHooksAddr,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func TestHarnessHooksExpandFlatten(t *testing.T) {
	hooks := []bactypes.HarnessHook{
		&bactypes.HarnessHookMemberBeforeInvocation{Value: bactypes.HarnessBeforeInvocationHook{
			Name: aws.String("a"),
			Target: &bactypes.HarnessHookTargetMemberLambda{Value: bactypes.HarnessHookLambdaTarget{
				Arn:            aws.String(testHookLambdaArn),
				TimeoutSeconds: aws.Int32(5),
				FailureMode:    bactypes.HarnessHookFailureModeAllow,
			}},
		}},
		&bactypes.HarnessHookMemberBeforeToolCall{Value: bactypes.HarnessBeforeToolCallHook{
			Name:   aws.String("b"),
			Target: &bactypes.HarnessHookTargetMemberSns{Value: bactypes.HarnessHookSnsTarget{Arn: aws.String(testHookSnsArn)}},
		}},
		&bactypes.HarnessHookMemberAfterToolCall{Value: bactypes.HarnessAfterToolCallHook{
			Name:   aws.String("c"),
			Target: &bactypes.HarnessHookTargetMemberEventBridge{Value: bactypes.HarnessHookEventBridgeTarget{Arn: aws.String(testHookBusArn)}},
		}},
		&bactypes.HarnessHookMemberAfterInvocation{Value: bactypes.HarnessAfterInvocationHook{
			Name:   aws.String("d"),
			Target: &bactypes.HarnessHookTargetMemberSns{Value: bactypes.HarnessHookSnsTarget{Arn: aws.String(testHookSnsArn)}},
		}},
	}

	if got := expandHarnessHooks(flattenHarnessHooks(hooks)); !reflect.DeepEqual(got, hooks) {
		t.Errorf("hooks changed in a flatten and expand round trip:\n got: %s\nwant: %s", testJson(got), testJson(hooks))
	}

	if got := flattenHarnessHooks(nil); got == nil || len(got) != 0 {
		t.Errorf("expected no hooks to flatten to an empty list, got %#v", got)
	}
	if got := expandHarnessHooks(nil); got == nil || len(got) != 0 {
		t.Errorf("expected no hooks to expand to an empty list, got %#v", got)
	}

	// A Lambda target that comes back without the optional members gets the API defaults.
	bare := flattenHarnessHooks([]bactypes.HarnessHook{
		&bactypes.HarnessHookMemberBeforeToolCall{Value: bactypes.HarnessBeforeToolCallHook{
			Name:   aws.String("bare"),
			Target: &bactypes.HarnessHookTargetMemberLambda{Value: bactypes.HarnessHookLambdaTarget{Arn: aws.String(testHookLambdaArn)}},
		}},
	})
	lambda := bare[0].BeforeToolCall[0].Target[0].Lambda[0]
	if lambda.TimeoutSeconds.ValueInt32() != 60 || lambda.FailureMode.ValueString() != "deny" {
		t.Errorf("expected lambda defaults 60 and deny, got %d and %s", lambda.TimeoutSeconds.ValueInt32(), lambda.FailureMode.ValueString())
	}
}

func testJson(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
