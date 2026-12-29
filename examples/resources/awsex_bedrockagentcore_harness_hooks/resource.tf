# The harness itself is managed by the hashicorp/aws provider.
resource "awsex_bedrockagentcore_harness_hooks" "example" {
  harness_id = aws_bedrockagentcore_harness.example.harness_id

  # A Lambda target can allow or deny the tool call.
  hook {
    before_tool_call {
      name = "deny_builtins"
      target {
        lambda {
          arn             = aws_lambda_function.deny_builtins.arn
          timeout_seconds = 5
          failure_mode    = "deny"
        }
      }
    }
  }

  # SNS and EventBridge targets are notification only.
  hook {
    after_tool_call {
      name = "record_tool_result"
      target {
        sns {
          arn = aws_sns_topic.harness_tool_events.arn
        }
      }
    }
  }

  hook {
    after_invocation {
      name = "record_invocation"
      target {
        event_bridge {
          arn = aws_cloudwatch_event_bus.harness_events.arn
        }
      }
    }
  }
}
