package fsxml

import (
	"context"
	"encoding/xml"
	"strings"
)

// DefaultDialplanContext is the FreeSWITCH context served by the opencc entry
// dialplan. Other contexts return an empty document so FreeSWITCH can fall
// back to its local XML configuration.
const DefaultDialplanContext = "opencc"

// StaticProvider serves the minimal opencc entry dialplan. Business flow
// definitions live in the Go flow engine, not in this XML.
type StaticProvider struct{}

func NewStaticProvider() *StaticProvider {
	return &StaticProvider{}
}

func (p *StaticProvider) Directory(context.Context, string, string) ([]byte, error) {
	return []byte(emptyXML), nil
}

func (p *StaticProvider) Dialplan(_ context.Context, params map[string]string) ([]byte, error) {
	if params["context"] != DefaultDialplanContext {
		return []byte(emptyXML), nil
	}
	domain := strings.ToLower(strings.TrimSpace(params["domain"]))
	if domain == "" {
		domain = "default"
	}
	var escaped strings.Builder
	if err := xml.EscapeText(&escaped, []byte(domain)); err != nil {
		return nil, err
	}
	return []byte(openccEntryDialplan(escaped.String())), nil
}

func openccEntryDialplan(domain string) string {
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
          <action application="set" data="cc_flow_id=default"/>
          <action application="set" data="cc_flow_version=0"/>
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
