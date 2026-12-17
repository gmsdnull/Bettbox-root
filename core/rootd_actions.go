//go:build bettboxd

package main

import (
	"context"
	"encoding/json"
	"net"
	"path"
	"slices"
	"strings"

	"core/rootcontrol"
)

type rootArgument uint8

const (
	rootNoArgument rootArgument = iota
	rootLabelArgument
	rootJSONObjectArgument
	rootIPArgument
	rootGeoArgument
	rootProviderArgument
	rootGCArgument
	rootDelayArgument
	rootDelaysArgument
)

// Only presentation operations are exposed here. Configuration/lifecycle writes
// stay in the transactional daemon API; app-local files never become root paths.
var rootPresentationActions = map[Method]rootArgument{
	getProxiesMethod:                   rootNoArgument,
	getTrafficMethod:                   rootNoArgument,
	getTrafficSnapshotMethod:           rootNoArgument,
	resetTrafficMethod:                 rootNoArgument,
	getConnectionsMethod:               rootNoArgument,
	getConnectionsSummaryMethod:        rootNoArgument,
	closeConnectionsMethod:             rootNoArgument,
	resetConnectionsMethod:             rootNoArgument,
	getCoreStatusMethod:                rootNoArgument,
	getMemoryMethod:                    rootNoArgument,
	getLogsMethod:                      rootNoArgument,
	clearLogsMethod:                    rootNoArgument,
	getExternalProvidersMethod:         rootNoArgument,
	flushFakeIPMethod:                  rootNoArgument,
	flushDnsCacheMethod:                rootNoArgument,
	getRequestsMethod:                  rootNoArgument,
	clearRequestsMethod:                rootNoArgument,
	startTrackRequestsMethod:           rootNoArgument,
	stopTrackRequestsMethod:            rootNoArgument,
	cancelSpeedTestMethod:              rootNoArgument,
	cancelStunTestMethod:               rootNoArgument,
	stopIperfServerMethod:              rootNoArgument,
	cancelIperfClientMethod:            rootNoArgument,
	cancelLocalPingMethod:              rootNoArgument,
	clearTrafficStatsMethod:            rootNoArgument,
	startToolProxyMethod:               rootNoArgument,
	stopToolProxyMethod:                rootNoArgument,
	Method("getInterfaces"):            rootNoArgument,
	closeConnectionMethod:              rootLabelArgument,
	closeGroupConnectionsMethod:        rootLabelArgument,
	checkDialerUDPMethod:               rootLabelArgument,
	getExternalProviderMethod:          rootLabelArgument,
	updateExternalProviderMethod:       rootLabelArgument,
	parseExternalProviderContentMethod: rootLabelArgument,
	startSpeedTestMethod:               rootJSONObjectArgument,
	probeSpeedTestMethod:               rootJSONObjectArgument,
	getSpeedTestServersMethod:          rootJSONObjectArgument,
	startStunTestMethod:                rootJSONObjectArgument,
	startIperfServerMethod:             rootJSONObjectArgument,
	startIperfClientMethod:             rootJSONObjectArgument,
	startLocalPingMethod:               rootJSONObjectArgument,
	testNodeMethod:                     rootJSONObjectArgument,
	routeTraceMethod:                   rootJSONObjectArgument,
	dnsQueryMethod:                     rootJSONObjectArgument,
	getTrafficStatsMethod:              rootJSONObjectArgument,
	getCountryCodeMethod:               rootIPArgument,
	updateGeoDataMethod:                rootGeoArgument,
	sideLoadExternalProviderMethod:     rootProviderArgument,
	forceGcMethod:                      rootGCArgument,
	asyncTestDelayMethod:               rootDelayArgument,
	asyncTestDelaysMethod:              rootDelaysArgument,
}

func rootActionCapabilities() []string {
	methods := make([]string, 0, len(rootPresentationActions))
	for method := range rootPresentationActions {
		methods = append(methods, string(method))
	}
	slices.Sort(methods)
	return methods
}

// A slow probe must not hold the lifecycle lock: cancellation and stopping the
// proxy must remain available while a network test is waiting on its target.
func rootConcurrentAction(name string) bool {
	switch Method(name) {
	case asyncTestDelayMethod, asyncTestDelaysMethod,
		startSpeedTestMethod, probeSpeedTestMethod, getSpeedTestServersMethod, cancelSpeedTestMethod,
		startStunTestMethod, cancelStunTestMethod,
		startIperfServerMethod, stopIperfServerMethod, startIperfClientMethod, cancelIperfClientMethod,
		startLocalPingMethod, cancelLocalPingMethod, testNodeMethod, routeTraceMethod, dnsQueryMethod,
		getTrafficStatsMethod, clearTrafficStatsMethod, getRequestsMethod, clearRequestsMethod,
		startTrackRequestsMethod, stopTrackRequestsMethod, getMemoryMethod:
		return true
	default:
		return false
	}
}

func rootActionData(method Method, raw json.RawMessage) (any, error) {
	kind, ok := rootPresentationActions[method]
	if !ok {
		return nil, rootError("unsupported_method", "method is not available in Bettbox Root mode")
	}
	invalid := rootError("bad_request", "invalid action parameters")
	if kind == rootNoArgument {
		if !rootNoData(raw) {
			return nil, invalid
		}
		return nil, nil
	}
	if kind == rootGCArgument {
		if rootNoData(raw) {
			return nil, nil
		}
		var value any
		if json.Unmarshal(raw, &value) != nil {
			return nil, invalid
		}
		switch value {
		case true, false, "true", "false", "free", "":
			return value, nil
		default:
			return nil, invalid
		}
	}
	var body string
	if json.Unmarshal(raw, &body) != nil {
		return nil, invalid
	}
	switch kind {
	case rootLabelArgument:
		if !rootLabel(body) {
			return nil, invalid
		}
	case rootIPArgument:
		if len(body) > 64 || net.ParseIP(body) == nil {
			return nil, invalid
		}
	case rootJSONObjectArgument:
		var object map[string]json.RawMessage
		if body == "" {
			body = "{}"
		}
		if len(body) > 256*1024 || json.Unmarshal([]byte(body), &object) != nil || object == nil {
			return nil, invalid
		}
	case rootGeoArgument:
		var params map[string]string
		if len(body) > 1024 || rootcontrol.Decode([]byte(body), &params) != nil || len(params) != 2 {
			return nil, invalid
		}
		allowed := map[string]string{"MMDB": "geoip.metadb", "ASN": "ASN.mmdb", "GeoSite": "GeoSite.dat"}
		if name, ok := allowed[params["geo-type"]]; !ok || params["geo-name"] != name || path.Base(name) != name {
			return nil, invalid
		}
	case rootProviderArgument:
		var params map[string]string
		if len(body) > rootMaxYAML+8192 || rootcontrol.Decode([]byte(body), &params) != nil || len(params) != 2 || !rootLabel(params["providerName"]) || len(params["data"]) == 0 || len(params["data"]) > rootMaxYAML {
			return nil, invalid
		}
	case rootDelayArgument:
		var params TestDelayParams
		if len(body) > 8192 || rootcontrol.Decode([]byte(body), &params) != nil || !rootLabel(params.ProxyName) || !rootHTTP(params.TestUrl) || params.Timeout < 1 || params.Timeout > 10000 {
			return nil, invalid
		}
	case rootDelaysArgument:
		var params testDelaysParams
		if len(body) > 256*1024 || rootcontrol.Decode([]byte(body), &params) != nil || len(params.Targets) > 384 || params.Timeout < 1 || params.Timeout > 10000 {
			return nil, invalid
		}
		for _, target := range params.Targets {
			if !rootLabel(target.Name) || !rootHTTP(target.Url) {
				return nil, invalid
			}
		}
		params.Concurrency = min(max(params.Concurrency, 1), 16)
		encoded, _ := json.Marshal(params)
		body = string(encoded)
	}
	return body, nil
}

func rootAction(ctx context.Context, req rootcontrol.Request) (any, error) {
	return rootActionWithDispatcher(ctx, req, rootDispatchAction)
}

type rootActionDispatcher func(context.Context, Method, any, ActionResult)

func rootDispatchAction(ctx context.Context, method Method, data any, reply ActionResult) {
	if method == Method("getInterfaces") {
		// getInterfaces normally lives in the platform dispatcher, not the
		// shared action switch. The daemon owns its own network namespace view.
		reply.success(handleGetInterfaces())
		return
	}
	handleAction(&Action{Method: method, Data: data, Context: ctx}, reply)
}

func rootActionWithDispatcher(ctx context.Context, req rootcontrol.Request, dispatch rootActionDispatcher) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	method := Method(req.Method)
	if req.Method == "resetConnections" {
		method = resetConnectionsMethod
	}
	data, err := rootActionData(method, req.Data)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, rootError("timeout", "Mihomo action timed out")
	}
	result := make(chan ActionResult, 1)
	reply := ActionResult{Method: method, reply: func(value ActionResult) {
		select {
		case result <- value:
		default:
		}
	}}
	go func() {
		dispatch(ctx, method, data, reply)
	}()
	select {
	case value := <-result:
		if ctx.Err() != nil {
			return nil, rootError("timeout", "Mihomo action timed out")
		}
		if value.Code != 0 {
			return nil, rootError("core_failed", "Mihomo action failed")
		}
		return value.Data, nil
	case <-ctx.Done():
		return nil, rootError("timeout", "Mihomo action timed out")
	}
}

func rootPresentationEvent(kind string) bool {
	switch kind {
	case string(LogMessage), string(GroupsChangedMessage), string(DelaysMessage), string(RequestMessage), "speedTest", "stunTest", "iperf", "localPing":
		return true
	default:
		return false
	}
}

func validRootGeoURL(raw string) bool {
	return raw == "" || (len(raw) <= 4096 && rootHTTP(raw) && !strings.ContainsAny(raw, "\r\n\x00"))
}
