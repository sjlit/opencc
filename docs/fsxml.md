# FreeSWITCH `/fs/xml` entry dialplan

阶段 2.1 只让 `/fs/xml` 提供 `opencc` context 的入口 dialplan。业务 IVR/ACD
流程后续由 opencc Flow Engine 通过 ESL 接管，不写进 XML。

## opencc 返回的 dialplan

```xml
<document type="freeswitch/xml">
  <section name="dialplan">
    <context name="opencc">
      <extension name="opencc_entry">
        <condition field="destination_number" expression="^.*$">
          <action application="set" data="cc_call_uuid=${call_uuid}"/>
          <action application="set" data="cc_call_id=${call_uuid}"/>
          <action application="set" data="cc_domain=<请求 domain>"/>
          <action application="set" data="cc_primary=true"/>
          <action application="set" data="cc_role=caller"/>
          <action application="set" data="cc_flow_id=default"/>
          <action application="set" data="cc_flow_version=1"/>
          <action application="export" data="cc_call_uuid=${call_uuid}"/>
          <action application="export" data="cc_domain=<请求 domain>"/>
          <action application="answer"/>
          <action application="park"/>
        </condition>
      </extension>
    </context>
  </section>
</document>
```

注意：

- dialplan binding 的 xml_curl 请求实测**没有** `domain` 表单字段；domain 依次取
  `variable_cc_transfer_domain`、`variable_cc_domain`、`variable_domain_name`、
  `variable_requested_domain_name`、`variable_sip_to_host`，再回退
  `domain`/`key_value`/`default`，最终写入 `cc_domain`；
- 不要写裸 `<action application="export" data="cc_call_id"/>`。实测
  FreeSWITCH 会把 `cc_call_id` 解释为导出变量并置为 `UNDEF`。
- 需要把 Call ID 传给 B-leg 时，在 `originate` 中设置
  `export_vars=cc_call_uuid,cc_domain`，或显式 `export cc_call_uuid=${call_uuid}`。
- 非 `opencc` context 返回空 `<document type="freeswitch/xml"></document>`，
  FreeSWITCH 会回退到本地静态 XML。

## 测试环境配置

### `xml_curl.conf.xml`

只绑定 dialplan：

```xml
<configuration name="xml_curl.conf" description="cURL XML Gateway">
  <bindings>
    <binding name="opencc">
      <param name="gateway-url"
             value="http://192.168.6.76:32180/fs/xml"
             bindings="dialplan"/>
      <param name="timeout" value="5"/>
    </binding>
  </bindings>
</configuration>
```

directory 保持静态，不绑定 `mod_xml_curl`。

### `default.xml` 测试入口

在 `route` extension 之前加：

```xml
<extension name="opencc_test">
  <condition field="destination_number" expression="^9999$">
    <action application="transfer" data="9999 XML opencc"/>
  </condition>
</extension>
```

这样 `9999` 进入 `opencc` context，其他号码继续走原来的 `router.lua`。

### 加载

```bash
fs_cli -x "load mod_xml_curl"
fs_cli -x "reload mod_xml_curl"
fs_cli -x "reloadxml"
```

## 验证

从 FreeSWITCH 主机请求：

```bash
curl -X POST \
  -d "section=dialplan&Hunt-Context=opencc&domain=ssa.dialme.cn" \
  http://192.168.6.76:32180/fs/xml
```

应返回 `opencc` context。

测试呼叫：

```bash
fs_cli -x "originate {origination_caller_id_number=1000}loopback/9999 &park()"
```

预期：

- `loopback/9999-b` 的 `context=opencc`；
- `cc_call_uuid`、`cc_call_id`、`cc_domain`、`cc_primary`、`cc_role`、
  `cc_flow_id`、`cc_flow_version` 已设置；
- opencc `/api/v1/domains/{domain}/calls` 能看到 `answered` 的 Call；
- 默认 context 的呼叫仍走 `router.lua`。

## 回滚

备份文件：

- `/apps/simulate/conf/autoload_configs/xml_curl.conf.xml.bak.20261207`
- `/apps/simulate/conf/dialplan/default.xml.bak.20261207b`

恢复后执行：

```bash
fs_cli -x "reload mod_xml_curl"
fs_cli -x "reloadxml"
```
