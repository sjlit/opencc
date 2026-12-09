package fsxml

import (
	"context"
	"encoding/xml"
	"errors"
	"strconv"
	"strings"

	"github.com/sjlit/opencc/internal/store"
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

// DeviceProvider supplies the directory configuration stored in MySQL. It is
// kept as a small interface so fsxml tests do not need a database.
type DeviceProvider interface {
	GetDevice(ctx context.Context, domain, extension string) (*store.Device, error)
	ListDevices(ctx context.Context, domain string) ([]store.Device, error)
	CountDevices(ctx context.Context, domain string) (int64, error)
}

// StaticProvider serves the minimal opencc entry dialplan and, when a device
// provider is configured, the MySQL-backed directory. Business flow
// definitions live in the Go flow engine, not in this XML.
type StaticProvider struct {
	routes  InboundRouteProvider
	devices DeviceProvider
}

func NewStaticProvider(routes ...InboundRouteProvider) *StaticProvider {
	p := &StaticProvider{}
	if len(routes) > 0 {
		p.routes = routes[0]
	}
	return p
}

// NewProvider creates the production provider with both dialplan routing and
// dynamic directory support.
func NewProvider(routes InboundRouteProvider, devices DeviceProvider) *StaticProvider {
	p := NewStaticProvider(routes)
	p.devices = devices
	return p
}

func (p *StaticProvider) Directory(ctx context.Context, domain, user string) ([]byte, error) {
	if p.devices == nil {
		// Backward-compatible behavior: let FreeSWITCH fall back to static XML.
		return []byte(emptyXML), nil
	}
	domain = strings.ToLower(strings.TrimSpace(domain))
	if domain == "" {
		domain = "default"
	}
	user = strings.TrimSpace(user)
	if user != "" {
		device, err := p.devices.GetDevice(ctx, domain, user)
		if err != nil {
			if errors.Is(err, store.ErrDeviceNotFound) {
				// An entirely unconfigured domain is treated as "not migrated
				// yet" so FreeSWITCH can fall back to static XML during the
				// initial xml_curl rollout. Once any device exists, missing or
				// disabled users are denied.
				count, countErr := p.devices.CountDevices(ctx, domain)
				if countErr != nil {
					return nil, countErr
				}
				if count == 0 {
					return []byte(emptyXML), nil
				}
				return []byte(directoryNotFoundXML), nil
			}
			return nil, err
		}
		if !device.Enabled {
			return []byte(directoryNotFoundXML), nil
		}
		return marshalDirectory(domain, []store.Device{*device})
	}

	devices, err := p.devices.ListDevices(ctx, domain)
	if err != nil {
		return nil, err
	}
	if len(devices) == 0 {
		// Same rollout rule as the single-user path: an empty table falls back
		// to the local static directory instead of serving an empty domain.
		return []byte(emptyXML), nil
	}
	enabled := devices[:0]
	for _, device := range devices {
		if device.Enabled {
			enabled = append(enabled, device)
		}
	}
	return marshalDirectory(domain, enabled)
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

const directoryNotFoundXML = `<?xml version="1.0" encoding="UTF-8"?>
<document type="freeswitch/xml">
  <section name="result">
    <result status="user not found"/>
  </section>
</document>`

const directoryDialString = `{^^:sip_invite_domain=${dialed_domain}:presence_id=${dialed_user}@${dialed_domain}}${sofia_contact(*/${dialed_user}@${dialed_domain})},${verto_contact(${dialed_user}@${dialed_domain})}`

type directoryValue struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

type directoryParams struct {
	Param []directoryValue `xml:"param"`
}

type directoryVariables struct {
	Variable []directoryValue `xml:"variable"`
}

type directoryUser struct {
	ID        string             `xml:"id,attr"`
	Params    directoryParams    `xml:"params"`
	Variables directoryVariables `xml:"variables"`
}

type directoryUsers struct {
	User []directoryUser `xml:"user"`
}

type directoryGroup struct {
	Name  string         `xml:"name,attr"`
	Users directoryUsers `xml:"users"`
}

type directoryGroups struct {
	Group directoryGroup `xml:"group"`
}

type directoryDomain struct {
	Name   string          `xml:"name,attr"`
	Alias  string          `xml:"alias,attr,omitempty"`
	Params directoryParams `xml:"params"`
	Groups directoryGroups `xml:"groups"`
}

type directorySection struct {
	Name   string          `xml:"name,attr"`
	Domain directoryDomain `xml:"domain"`
}

type directoryDocument struct {
	XMLName xml.Name         `xml:"document"`
	Type    string           `xml:"type,attr"`
	Section directorySection `xml:"section"`
}

func marshalDirectory(domain string, devices []store.Device) ([]byte, error) {
	doc := directoryDocument{
		Type: "freeswitch/xml",
		Section: directorySection{
			Name: "directory",
			Domain: directoryDomain{
				Name:  domain,
				Alias: "true",
				Params: directoryParams{Param: []directoryValue{
					{Name: "dial-string", Value: directoryDialString},
				}},
				Groups: directoryGroups{Group: directoryGroup{
					Name:  "default",
					Users: directoryUsers{User: make([]directoryUser, 0, len(devices))},
				}},
			},
		},
	}
	for _, device := range devices {
		doc.Section.Domain.Groups.Group.Users.User = append(doc.Section.Domain.Groups.Group.Users.User, directoryUserFromDevice(device))
	}
	body, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), body...), nil
}

func directoryUserFromDevice(device store.Device) directoryUser {
	extension := strings.TrimSpace(device.Extension)
	displayName := strings.TrimSpace(device.DisplayName)
	if displayName == "" {
		displayName = extension
	}
	callerName := strings.TrimSpace(device.CallerIDName)
	if callerName == "" {
		callerName = displayName
	}
	callerNumber := strings.TrimSpace(device.CallerIDNumber)
	if callerNumber == "" {
		callerNumber = extension
	}
	userContext := strings.TrimSpace(device.UserContext)
	if userContext == "" {
		userContext = "default"
	}
	callTimeout := device.CallTimeout
	if callTimeout <= 0 {
		callTimeout = 30
	}
	user := directoryUser{
		ID: extension,
		Params: directoryParams{Param: []directoryValue{
			{Name: "password", Value: device.Password},
			{Name: "vm-password", Value: device.Password},
		}},
		Variables: directoryVariables{Variable: []directoryValue{
			{Name: "toll_allow", Value: "domestic,international,local"},
			{Name: "accountcode", Value: extension},
			{Name: "user_context", Value: userContext},
			{Name: "effective_caller_id_name", Value: callerName},
			{Name: "effective_caller_id_number", Value: callerNumber},
			{Name: "outbound_caller_id_name", Value: "$${outbound_caller_name}"},
			{Name: "outbound_caller_id_number", Value: "$${outbound_caller_id}"},
			{Name: "callgroup", Value: "techsupport"},
			{Name: "ring_timeout", Value: strconv.Itoa(callTimeout)},
		}},
	}
	return user
}
