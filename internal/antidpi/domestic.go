package antidpi

import (
	"encoding/json"
	"fmt"
	"slices"
)

const DomesticOutboundTag = "xui-antidpi-domestic-block"

// ApplyDomesticXray adds destination rules only for the supplied client
// inbounds. It never rewrites the original template or its default outbound.
// Domain and IP matches must be separate rules (Xray combines fields with AND).
func ApplyDomesticXray(routing, outbounds []byte, tags []string) ([]byte, []byte, error) {
	tags = slices.Clone(tags)
	tags = slices.DeleteFunc(tags, func(tag string) bool { return tag == "" })
	slices.Sort(tags)
	tags = slices.Compact(tags)
	if len(tags) == 0 {
		return routing, outbounds, nil
	}
	var route map[string]json.RawMessage
	if err := json.Unmarshal(routing, &route); err != nil {
		return nil, nil, fmt.Errorf("domestic block routing: %w", err)
	}
	if route == nil {
		route = make(map[string]json.RawMessage)
	}
	var rules []json.RawMessage
	if raw := route["rules"]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &rules); err != nil {
			return nil, nil, fmt.Errorf("domestic block rules: %w", err)
		}
	}
	var outs []json.RawMessage
	if err := json.Unmarshal(outbounds, &outs); err != nil {
		return nil, nil, fmt.Errorf("domestic block outbounds: %w", err)
	}
	if len(outs) == 0 {
		return nil, nil, fmt.Errorf("domestic block requires an existing default outbound")
	}
	for _, raw := range outs {
		var out struct {
			Tag string `json:"tag"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, nil, err
		}
		if out.Tag == DomesticOutboundTag {
			return nil, nil, fmt.Errorf("reserved domestic block outbound tag already exists")
		}
	}
	domain, err := json.Marshal(map[string]any{
		"type": "field", "inboundTag": tags, "outboundTag": DomesticOutboundTag,
		"domain": []string{"domain:ru", "domain:su", "domain:xn--p1ai", "geosite:category-ru"},
	})
	if err != nil {
		return nil, nil, err
	}
	ip, err := json.Marshal(map[string]any{
		"type": "field", "inboundTag": tags, "outboundTag": DomesticOutboundTag,
		"ip": []string{"geoip:ru"},
	})
	if err != nil {
		return nil, nil, err
	}
	route["rules"], err = json.Marshal(append([]json.RawMessage{domain, ip}, rules...))
	if err != nil {
		return nil, nil, err
	}
	newRoute, err := json.Marshal(route)
	if err != nil {
		return nil, nil, err
	}
	block, err := json.Marshal(map[string]string{"protocol": "blackhole", "tag": DomesticOutboundTag})
	if err != nil {
		return nil, nil, err
	}
	newOuts, err := json.Marshal(append(outs, block))
	return newRoute, newOuts, err
}
