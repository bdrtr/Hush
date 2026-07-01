package hush

import (
	"reflect"

	"github.com/bdrtr/hush/internal/router"
)

// routeInfo carries the boot-time metadata a route contributes to OpenAPI. reflect
// is used HERE (registration) and never on the request hot path.
type routeInfo struct {
	method      router.Method
	pattern     string
	summary     string
	description string
	tags        []string
	reqType     reflect.Type
	queryType   reflect.Type
	respType    reflect.Type
	respStatus  int
	hasReq      bool
	hasResp     bool
}

// Meta is a route metadata option applied at registration.
type Meta func(*routeInfo)

// WithSummary sets the OpenAPI summary.
func WithSummary(s string) Meta { return func(ri *routeInfo) { ri.summary = s } }

// WithDescription sets the OpenAPI description.
func WithDescription(s string) Meta { return func(ri *routeInfo) { ri.description = s } }

// WithTags adds OpenAPI tags.
func WithTags(tags ...string) Meta {
	return func(ri *routeInfo) { ri.tags = append(ri.tags, tags...) }
}

// WithBody declares the request body type T for OpenAPI and (v1) decoder caching.
func WithBody[T any]() Meta {
	return func(ri *routeInfo) { ri.reqType = typeOf[T](); ri.hasReq = true }
}

// WithQuery declares the query-parameter type T for OpenAPI.
func WithQuery[T any]() Meta {
	return func(ri *routeInfo) { ri.queryType = typeOf[T]() }
}

// WithResponse declares the response type T (and its status) for OpenAPI.
func WithResponse[T any](status int) Meta {
	return func(ri *routeInfo) {
		ri.respType = typeOf[T]()
		ri.respStatus = status
		ri.hasResp = true
	}
}

func typeOf[T any]() reflect.Type { return reflect.TypeOf((*T)(nil)).Elem() }
