package fsxml

import (
	"context"
	_ "embed"
	"encoding/xml"
	"errors"
	"strconv"
	"strings"

	"github.com/sjlit/opencc/internal/routing"
)

//go:embed sofia_profile.xml
var sofiaProfileTemplate string

// DefaultDialplanContext is the FreeSWITCH context served by the opencc entry
// dialplan. Other contexts return an empty document so FreeSWITCH can fall
// back to its local XML configuration.
const DefaultDialplanContext = "opencc"

// OutboundDialplanContext is used by registered devices dialing external
// numbers. The static default context transfers those calls here.
const OutboundDialplanContext = "opencc_outbound"

// InboundRouteProvider resolves a called number to a flow. It is intentionally
// small so store.InboundRouteRepository can implement it without coupling the
// XML package to the database.
type InboundRouteProvider interface {
	LookupInbound(ctx context.Context, domain, destination string) (flowID string, flowVersion int, found bool, err error)
}

// FlowVersionResolver resolves a symbolic active flow release to a concrete
// revision. The entry dialplan pins that revision on the channel.
type FlowVersionResolver interface {
	ResolveFlowActive(ctx context.Context, domain, flowID string) (int, bool)
}

// DeviceProvider supplies the directory configuration stored in MySQL. It is
// kept as a small interface so fsxml tests do not need a database.
type DeviceProvider interface {
	GetDevice(ctx context.Context, domain, number string) (*routing.Device, error)
	ListDevices(ctx context.Context, domain string) ([]routing.Device, error)
}

// TrunkProvider supplies remote-register trunks, which also appear in the
// FreeSWITCH directory so their gateways can register to us.
type TrunkProvider interface {
	GetRemoteRegister(ctx context.Context, domain, user string) (*routing.Trunk, error)
	ListRemoteRegisters(ctx context.Context, domain string) ([]routing.Trunk, error)
	ListGateways(ctx context.Context) ([]routing.Trunk, error)
}

// DomainValidator reports whether a tenant domain is configured. It is
// optional for tests and older providers.
type DomainValidator interface {
	DomainExists(ctx context.Context, domain string) (bool, error)
}

// OutboundRouteProvider resolves an external number to a trunk.
type OutboundRouteProvider interface {
	LookupOutbound(ctx context.Context, domain, destination string) (*routing.OutboundRoute, *routing.Trunk, error)
}

// StaticProvider serves the minimal opencc entry dialplan and, when a device
// provider is configured, the MySQL-backed directory. Business flow
// definitions live in the Go flow engine, not in this XML.
type StaticProvider struct {
	routes   InboundRouteProvider
	devices  DeviceProvider
	trunks   TrunkProvider
	outbound OutboundRouteProvider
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

// NewFullProvider wires directory trunks and outbound routing in addition to
// the original device/inbound providers.
func NewFullProvider(routes InboundRouteProvider, devices DeviceProvider, trunks TrunkProvider, outbound OutboundRouteProvider) *StaticProvider {
	p := NewProvider(routes, devices)
	p.trunks = trunks
	p.outbound = outbound
	return p
}

func (p *StaticProvider) domainKnown(ctx context.Context, domain string) (bool, error) {
	if p.routes == nil {
		return true, nil
	}
	checker, ok := p.routes.(DomainValidator)
	if !ok {
		return true, nil
	}
	return checker.DomainExists(ctx, domain)
}

func (p *StaticProvider) Directory(ctx context.Context, domain, user string) ([]byte, error) {
	domain = strings.ToLower(strings.TrimSpace(domain))
	if domain == "" {
		domain = "default"
	}
	known, err := p.domainKnown(ctx, domain)
	if err != nil {
		return nil, err
	}
	if !known {
		return []byte(directoryNotFoundXML), nil
	}
	user = strings.TrimSpace(user)
	if p.devices == nil && p.trunks == nil {
		// Dynamic directory ownership is exclusive: never return an empty
		// document that lets FreeSWITCH fall back to static XML accounts.
		if user != "" {
			return []byte(directoryNotFoundXML), nil
		}
		return marshalDirectory(domain, nil)
	}
	if user != "" {
		if p.devices != nil {
			device, err := p.devices.GetDevice(ctx, domain, user)
			if err == nil {
				if !device.Enabled {
					return []byte(directoryNotFoundXML), nil
				}
				return marshalDirectory(domain, []directoryUserConfig{directoryUserFromDevice(*device)})
			}
			if !errors.Is(err, routing.ErrDeviceNotFound) {
				return nil, err
			}
		}
		if p.trunks != nil {
			trunk, err := p.trunks.GetRemoteRegister(ctx, domain, user)
			if err == nil {
				return marshalDirectory(domain, []directoryUserConfig{directoryUserFromTrunk(*trunk)})
			}
			if !errors.Is(err, routing.ErrTrunkNotFound) {
				return nil, err
			}
		}
		return []byte(directoryNotFoundXML), nil
	}

	users := make([]directoryUserConfig, 0)
	if p.devices != nil {
		devices, err := p.devices.ListDevices(ctx, domain)
		if err != nil {
			return nil, err
		}
		for _, device := range devices {
			if device.Enabled {
				users = append(users, directoryUserFromDevice(device))
			}
		}
	}
	if p.trunks != nil {
		trunks, err := p.trunks.ListRemoteRegisters(ctx, domain)
		if err != nil {
			return nil, err
		}
		for _, trunk := range trunks {
			users = append(users, directoryUserFromTrunk(trunk))
		}
	}
	return marshalDirectory(domain, users)
}

// Configuration serves the sofia.conf generated from peer/register trunks.
// remote-register trunks are directory users, not gateways, and are skipped.
func (p *StaticProvider) Configuration(ctx context.Context, name string) ([]byte, error) {
	if name != "sofia.conf" {
		return []byte(emptyXML), nil
	}
	var (
		trunks []routing.Trunk
		err    error
	)
	if p.trunks != nil {
		trunks, err = p.trunks.ListGateways(ctx)
		if err != nil {
			return nil, err
		}
	}
	gateways := make([]string, 0, len(trunks))
	for _, trunk := range trunks {
		if trunk.TrunkMode != routing.TrunkModePeer && trunk.TrunkMode != routing.TrunkModeRegister {
			continue
		}
		gateways = append(gateways, gatewayXML(trunk))
	}
	profile := injectGateways(sofiaProfileTemplate, gateways)
	body := `<?xml version="1.0" encoding="UTF-8"?>
<document type="freeswitch/xml">
  <section name="configuration">
    <configuration name="sofia.conf" description="opencc dynamic sofia profile">
      <global_settings>
        <param name="log-level" value="0"/>
      </global_settings>
      <profiles>
` + profile + `
      </profiles>
    </configuration>
  </section>
</document>`
	return []byte(body), nil
}

func injectGateways(profile string, gateways []string) string {
	start := strings.Index(profile, "<gateways>")
	end := strings.Index(profile, "</gateways>")
	if start < 0 || end < start {
		return profile
	}
	start += len("<gateways>")
	var body strings.Builder
	body.WriteString("\n")
	for _, gateway := range gateways {
		body.WriteString("    ")
		body.WriteString(gateway)
		body.WriteString("\n")
	}
	body.WriteString("  ")
	return profile[:start] + body.String() + profile[end:]
}

func gatewayXML(trunk routing.Trunk) string {
	register := "false"
	if trunk.TrunkMode == routing.TrunkModeRegister {
		register = "true"
	}
	fromDomain := trunk.FromDomain
	if fromDomain == "" {
		fromDomain = trunk.Domain
	}
	fromUser := trunk.FromUser
	if fromUser == "" {
		fromUser = trunk.Username
	}
	if trunk.TrunkMode == routing.TrunkModePeer && trunk.CallerIDNumber != "" {
		fromUser = trunk.CallerIDNumber
	}
	var b strings.Builder
	b.WriteString(`<gateway name="`)
	b.WriteString(escapeXMLValue(trunk.GatewayName))
	b.WriteString(`">`)
	writeGatewayParam(&b, "proxy", trunk.Proxy)
	writeGatewayParam(&b, "register", register)
	if trunk.TrunkMode == routing.TrunkModeRegister {
		writeGatewayParam(&b, "username", trunk.Username)
		writeGatewayParam(&b, "password", trunk.Password)
		writeGatewayParam(&b, "from-domain", fromDomain)
		if fromUser != "" {
			writeGatewayParam(&b, "from-user", fromUser)
		}
		writeGatewayParam(&b, "expire-seconds", strconv.Itoa(trunk.ExpireSeconds))
		writeGatewayParam(&b, "retry-seconds", strconv.Itoa(trunk.RetrySeconds))
	} else {
		writeGatewayParam(&b, "from-domain", fromDomain)
		if fromUser != "" {
			writeGatewayParam(&b, "from-user", fromUser)
		}
	}
	if trunk.CallerIDNumber != "" {
		writeGatewayParam(&b, "caller-id-in-from", "true")
	}
	if trunk.CodecPrefs != "" {
		writeGatewayParam(&b, "codec-prefs", trunk.CodecPrefs)
	}
	b.WriteString(`</gateway>`)
	return b.String()
}

func writeGatewayParam(b *strings.Builder, name, value string) {
	if value == "" {
		return
	}
	b.WriteString(`<param name="`)
	b.WriteString(escapeXMLValue(name))
	b.WriteString(`" value="`)
	b.WriteString(escapeXMLValue(value))
	b.WriteString(`"/>`)
}

func (p *StaticProvider) Dialplan(ctx context.Context, params map[string]string) ([]byte, error) {
	if params["context"] == OutboundDialplanContext {
		return p.outboundDialplan(ctx, params)
	}
	if params["context"] != DefaultDialplanContext {
		return []byte(emptyXML), nil
	}
	domain := strings.ToLower(strings.TrimSpace(params["domain"]))
	if domain == "" {
		domain = "default"
	}
	known, err := p.domainKnown(ctx, domain)
	if err != nil {
		return nil, err
	}
	if !known {
		return []byte(openccHangupDialplan("UNALLOCATED_NUMBER")), nil
	}
	flowID := "default"
	flowVersion := 0
	var resolver FlowVersionResolver
	if candidate, ok := p.routes.(FlowVersionResolver); ok {
		resolver = candidate
	}
	destination := strings.TrimSpace(params["destination"])
	if p.routes != nil && destination != "" {
		routeFlowID, routeVersion, found, err := p.routes.LookupInbound(ctx, domain, destination)
		if err != nil {
			return nil, err
		}
		if found && strings.TrimSpace(routeFlowID) != "" {
			flowID = strings.TrimSpace(routeFlowID)
			flowVersion = max(routeVersion, 0)
		}
	}
	if flowVersion <= 0 && resolver != nil {
		if active, ok := resolver.ResolveFlowActive(ctx, domain, flowID); ok {
			flowVersion = active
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
          <action application="set" data="cc_call_id=${call_uuid}"/>
          <action application="set" data="cc_domain=` + domain + `"/>
          <action application="set" data="cc_direction=inbound"/>
          <action application="set" data="cc_primary_leg=true"/>
          <action application="set" data="cc_leg_role=caller"/>
          <action application="set" data="cc_flow_id=` + flowID + `"/>
          <action application="set" data="cc_flow_version=` + strconv.Itoa(flowVersion) + `"/>
          <action application="export" data="cc_call_id=${call_uuid}"/>
          <action application="export" data="cc_domain=` + domain + `"/>
          <action application="answer"/>
          <action application="park"/>
        </condition>
      </extension>
    </context>
  </section>
</document>`
}

func (p *StaticProvider) outboundDialplan(ctx context.Context, params map[string]string) ([]byte, error) {
	domain := strings.ToLower(strings.TrimSpace(params["domain"]))
	if domain == "" {
		domain = "default"
	}
	known, err := p.domainKnown(ctx, domain)
	if err != nil {
		return nil, err
	}
	if !known {
		return []byte(outboundHangupDialplan("UNALLOCATED_NUMBER")), nil
	}
	destination := strings.TrimSpace(params["destination"])
	if p.outbound == nil || destination == "" {
		return []byte(outboundHangupDialplan("UNALLOCATED_NUMBER")), nil
	}
	route, trunk, err := p.outbound.LookupOutbound(ctx, domain, destination)
	if err != nil {
		if errors.Is(err, routing.ErrOutboundRouteNotFound) || errors.Is(err, routing.ErrTrunkNotFound) {
			return []byte(outboundHangupDialplan("UNALLOCATED_NUMBER")), nil
		}
		return nil, err
	}
	if route.StripDigits > len(destination) {
		return []byte(outboundHangupDialplan("UNALLOCATED_NUMBER")), nil
	}
	number := route.Prepend + destination[route.StripDigits:]
	callerNumber := strings.TrimSpace(params["caller_number"])
	callerName := strings.TrimSpace(params["caller_name"])
	switch route.CallerIDMode {
	case "trunk":
		if trunk.CallerIDNumber != "" {
			callerNumber = trunk.CallerIDNumber
		}
		if trunk.CallerIDName != "" {
			callerName = trunk.CallerIDName
		}
	case "custom":
		callerNumber = route.CallerIDNumber
	}
	if callerNumber == "" {
		callerNumber = number
	}
	if callerName == "" {
		callerName = callerNumber
	}
	endpoint := ""
	if trunk.TrunkMode == routing.TrunkModeRemoteRegister {
		if trunk.RegisterUser == "" {
			return []byte(outboundHangupDialplan("UNALLOCATED_NUMBER")), nil
		}
		endpoint = "user/" + trunk.RegisterUser + "@" + domain
	} else {
		if trunk.GatewayName == "" {
			return []byte(outboundHangupDialplan("UNALLOCATED_NUMBER")), nil
		}
		endpoint = "sofia/gateway/" + trunk.GatewayName + "/" + number
	}
	return []byte(outboundDialplanXML(domain, route.Name, trunk.Name, number, callerName, callerNumber, endpoint)), nil
}

func escapeXMLValue(value string) string {
	var builder strings.Builder
	if err := xml.EscapeText(&builder, []byte(value)); err != nil {
		return ""
	}
	return builder.String()
}

func outboundDialplanXML(domain, routeName, trunkName, number, callerName, callerNumber, endpoint string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<document type="freeswitch/xml">
  <section name="dialplan">
    <context name="` + OutboundDialplanContext + `">
      <extension name="opencc_outbound_entry">
        <condition field="destination_number" expression="^.*$">
          <action application="set" data="cc_domain=` + escapeXMLValue(domain) + `"/>
          <action application="set" data="cc_direction=outbound"/>
          <action application="set" data="cc_outbound_route=` + escapeXMLValue(routeName) + `"/>
          <action application="set" data="cc_trunk=` + escapeXMLValue(trunkName) + `"/>
          <action application="set" data="cc_outbound_number=` + escapeXMLValue(number) + `"/>
          <action application="set" data="effective_caller_id_name=` + escapeXMLValue(callerName) + `"/>
          <action application="set" data="effective_caller_id_number=` + escapeXMLValue(callerNumber) + `"/>
          <action application="export" data="cc_domain=` + escapeXMLValue(domain) + `"/>
          <action application="bridge" data="` + escapeXMLValue(endpoint) + `"/>
        </condition>
      </extension>
    </context>
  </section>
</document>`
}

func outboundHangupDialplan(cause string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<document type="freeswitch/xml">
  <section name="dialplan">
    <context name="` + OutboundDialplanContext + `">
      <extension name="opencc_outbound_entry">
        <condition field="destination_number" expression="^.*$">
          <action application="set" data="cc_direction=outbound"/>
          <action application="hangup" data="` + escapeXMLValue(cause) + `"/>
        </condition>
      </extension>
    </context>
  </section>
</document>`
}

func openccHangupDialplan(cause string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<document type="freeswitch/xml">
  <section name="dialplan">
    <context name="` + DefaultDialplanContext + `">
      <extension name="opencc_entry">
        <condition field="destination_number" expression="^.*$">
          <action application="hangup" data="` + escapeXMLValue(cause) + `"/>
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

type directoryUserConfig struct {
	ID             string
	Password       string
	DisplayName    string
	UserContext    string
	CallerIDName   string
	CallerIDNumber string
	CallTimeout    int
	// DeviceNumber is set only for managed devices, never for remote-register
	// trunks. It lets the telephony/CDR path attribute calls originated by a
	// registered device without relying on dialplan-specific variables.
	DeviceNumber string
}

func marshalDirectory(domain string, users []directoryUserConfig) ([]byte, error) {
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
					Users: directoryUsers{User: make([]directoryUser, 0, len(users))},
				}},
			},
		},
	}
	for _, user := range users {
		doc.Section.Domain.Groups.Group.Users.User = append(doc.Section.Domain.Groups.Group.Users.User, directoryUserXML(user))
	}
	body, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), body...), nil
}

func directoryUserXML(config directoryUserConfig) directoryUser {
	number := strings.TrimSpace(config.ID)
	displayName := strings.TrimSpace(config.DisplayName)
	if displayName == "" {
		displayName = number
	}
	callerName := strings.TrimSpace(config.CallerIDName)
	if callerName == "" {
		callerName = displayName
	}
	callerNumber := strings.TrimSpace(config.CallerIDNumber)
	if callerNumber == "" {
		callerNumber = number
	}
	userContext := strings.TrimSpace(config.UserContext)
	if userContext == "" {
		userContext = "default"
	}
	callTimeout := config.CallTimeout
	if callTimeout <= 0 {
		callTimeout = 30
	}
	variables := []directoryValue{
		{Name: "toll_allow", Value: "domestic,international,local"},
		{Name: "accountcode", Value: number},
		{Name: "user_context", Value: userContext},
		{Name: "effective_caller_id_name", Value: callerName},
		{Name: "effective_caller_id_number", Value: callerNumber},
		{Name: "outbound_caller_id_name", Value: "$${outbound_caller_name}"},
		{Name: "outbound_caller_id_number", Value: "$${outbound_caller_id}"},
		{Name: "callgroup", Value: "techsupport"},
		{Name: "ring_timeout", Value: strconv.Itoa(callTimeout)},
	}
	if deviceNumber := strings.TrimSpace(config.DeviceNumber); deviceNumber != "" {
		variables = append(variables, directoryValue{Name: "cc_device_number", Value: deviceNumber})
	}
	return directoryUser{
		ID: number,
		Params: directoryParams{Param: []directoryValue{
			{Name: "password", Value: config.Password},
			{Name: "vm-password", Value: config.Password},
		}},
		Variables: directoryVariables{Variable: variables},
	}
}

func directoryUserFromDevice(device routing.Device) directoryUserConfig {
	number := strings.TrimSpace(device.Number)
	return directoryUserConfig{
		ID:             number,
		Password:       device.Password,
		DisplayName:    device.DisplayName,
		UserContext:    device.UserContext,
		CallerIDName:   device.CallerIDName,
		CallerIDNumber: device.CallerIDNumber,
		CallTimeout:    device.CallTimeout,
		DeviceNumber:   number,
	}
}

func directoryUserFromTrunk(trunk routing.Trunk) directoryUserConfig {
	return directoryUserConfig{
		ID:             strings.TrimSpace(trunk.RegisterUser),
		Password:       trunk.RegisterPassword,
		DisplayName:    trunk.Name,
		UserContext:    "default",
		CallerIDName:   trunk.CallerIDName,
		CallerIDNumber: trunk.CallerIDNumber,
		CallTimeout:    30,
	}
}
