package rawhttp

import (
	"time"

	"github.com/projectdiscovery/rawhttp/clientpipeline"
)

// PipelineOptions contains options for pipelined http client
type PipelineOptions struct {
	Dialer              clientpipeline.DialFunc
	Host                string
	Timeout             time.Duration
	MaxConnections      int
	MaxPendingRequests  int
	AutomaticHostHeader bool
	// MaxBodySize is the most of a response body that is read into memory. A
	// longer body is returned as far as this limit, with Response.BodyTruncated
	// set, and the connection is closed after that response. Zero uses
	// clientpipeline.DefaultMaxBodySize.
	MaxBodySize int64
}

// DefaultPipelineOptions is the default options for pipelined http client
var DefaultPipelineOptions = PipelineOptions{
	Timeout:             30 * time.Second,
	MaxConnections:      5,
	MaxPendingRequests:  100,
	AutomaticHostHeader: true,
	MaxBodySize:         clientpipeline.DefaultMaxBodySize,
}
