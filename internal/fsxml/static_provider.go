package fsxml

import (
	"context"
	"encoding/xml"
	"strconv"
	"strings"
)

// DefaultDialplanContext is the FreeSWITCH context served by the opencc entry
// dialplan. Other contexts return an empty document so FreeSWITCH can fall
// back to its local XML configuration.
const DefaultDialplanContext = "opencc"

// InboundRouteProvider resolves a called number to a flow. It is intentionally
// small so store.InboundRouteRepository can implement it without coupling the
// XML package to the database.
type InboundRouteProvider interface {
	LookupInbound(ctx context.Context, domain, destination string) (flowID string, flowVersion int, found bool, err error)
}

// StaticProvider serves the minimal opencc entry dialplan. Business flow
// definitions live in the Go flow engine, not in this XML.
type StaticProvider struct {
	routes InboundRouteProvider
}

func NewStaticProvider(routes ...InboundRouteProvider) *StaticProvider {
	p := &StaticProvider{}
	if len(routes) > 0 {
		p.routes = routes[0]
	}
	return p
}

func (p *StaticProvider) Directory(context.Context, string, string) ([]byte, error) {
	return []byte(emptyXML), nil
}

func (p *StaticProvider) Dialplan(ctx context.Context, params map[string]string) ([]byte, error) {
	if params["context"] != DefaultDialplanContext {
		return []byte(emptyXML), nil
	}
	domain := strings.ToLower(strings.TrimSpace(params["domain"]))
	if domain == "" {
		domain = "default"
	}
	flowID := "default"
	flowVersion := 0
	destination := strings.TrimSpace(params["destination"])
	if p.routes != nil && destination != "" {
		routeFlowID, routeVersion, found, err := p.routes.LookupInbound(ctx, domain, destination)
		if err != nil {
			return nil, err
		}
		if found && strings.TrimSpace(routeFlowID) != "" {
			flowID = strings.TrimSpace(routeFlowID)
			flowVersion = routeVersion
			if flowVersion < 0 {
				flowVersion = 0
			}
		}
	}
	var escaped strings.Builder
	if err := xml.EscapeText(&escaped, []byte(domain)); err != nil {
		return nil, err
	}
	var escapedFlow strings.Builder
	if err := xml.EscapeText(&escapedFlow, []byte(flowID)); err != nil {
		return nil, err
	}
	return []byte(openccEntryDialplan(escaped.String(), escapedFlow.String(), flowVersion)), nil
}

func openccEntryDialplan(domain, flowID string, flowVersion int) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<document type="freeswitch/xml">
  <section name="dialplan">
    <context name="opencc">
      <extension name="opencc_entry">
        <condition field="destination_number" expression="^.*$">
          <action application="set" data="cc_call_uuid=${call_uuid}"/>
          <action application="set" data="cc_call_id=${call_uuid}"/>
          <action application="set" data="cc_domain=` + domain + `"/>
          <action application="set" data="cc_primary=true"/>
          <action application="set" data="cc_role=caller"/>
          <action application="set" data="cc_flow_id=` + flowID + `"/>
          <action application="set" data="cc_flow_version=` + strconv.Itoa(flowVersion) + `"/>
          <action application="export" data="cc_call_uuid=${call_uuid}"/>
          <action application="export" data="cc_domain=` + domain + `"/>
          <action application="answer"/>
          <action application="park"/>
        </condition>
      </extension>
    </context>
  </section>
</document>`
}
