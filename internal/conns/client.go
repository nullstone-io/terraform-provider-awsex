package conns

import (
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagentcorecontrol"
	"github.com/aws/aws-sdk-go-v2/service/cloudfront"
)

func (c *Client) BedrockAgentCoreControl() *bedrockagentcorecontrol.Client {
	return bedrockagentcorecontrol.NewFromConfig(c.Config)
}

type Client struct {
	Config aws.Config
}

func (c *Client) Cloudfront() *cloudfront.Client {
	return cloudfront.NewFromConfig(c.Config)
}
