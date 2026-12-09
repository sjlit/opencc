# FreeSWITCH `/fs/xml`

`/fs/xml` 现在提供两部分：

- `section=directory`：从 MySQL `devices` 生成 SIP 分机目录；
- `section=dialplan`：只提供 `opencc` context 的入口 dialplan。

业务 IVR/ACD 仍由 opencc Flow Engine 通过 ESL 执行，不写进 XML。

## Directory

数据来源：

```text
devices 表
  domain, extension, display_name, password, call_timeout, contact,
  user_context, caller_id_name, caller_id_number, enabled
```

请求：

```text
POST /fs/xml
section=directory
domain=ssa.dialme.cn
user=15626585645
```

- `user` 非空：返回该分机；
- `user` 为空：返回该 domain 下所有 enabled 分机；
- 该 domain 在 `devices` 中**一条记录都没有**：返回空
  `<document type="freeswitch/xml"></document>`，由 FreeSWITCH 回退到本地静态
  directory，避免首次切换 xml_curl 时因未导入分机导致全部无法注册；
- 该 domain 已有设备记录，但请求的分机不存在或 disabled：返回

```xml
<document type="freeswitch/xml">
  <section name="result">
    <result status="user not found"/>
  </section>
</document>
```

> 一个 domain 只要在 `devices` 里存在任意记录（包括 disabled），就视为已接管：
> 未导入的分机不会被静态 XML 兜底。切换前应把该 domain 的所有分机导入。

生成的目录示例：

```xml
<?xml version="1.0" encoding="UTF-8"?>
<document type="freeswitch/xml">
  <section name="directory">
    <domain name="ssa.dialme.cn" alias="true">
      <params>
        <param name="dial-string"
               value="{^^:sip_invite_domain=${dialed_domain}:presence_id=${dialed_user}@${dialed_domain}}${sofia_contact(*/${dialed_user}@${dialed_domain})}"/>
      </params>
      <groups>
        <group name="default">
          <users>
            <user id="15626585645">
              <params>
                <param name="password" value="..."/>
                <param name="vm-password" value="..."/>
              </params>
              <variables>
                <variable name="toll_allow" value="domestic,international,local"/>
                <variable name="accountcode" value="15626585645"/>
                <variable name="user_context" value="default"/>
                <variable name="effective_caller_id_name" value="15626585645"/>
                <variable name="effective_caller_id_number" value="15626585645"/>
                <variable name="outbound_caller_id_name" value="$${outbound_caller_name}"/>
                <variable name="outbound_caller_id_number" value="$${outbound_caller_id}"/>
                <variable name="callgroup" value="techsupport"/>
                <variable name="ring_timeout" value="30"/>
              </variables>
            </user>
          </users>
        </group>
      </groups>
    </domain>
  </section>
</document>
```

说明：

- 设备配置通过 `/api/v1/domains/{domain}/devices` 管理；
- 密码目前为明文存储，API 不返回密码；
- 修改/禁用/删除后，下一次 REGISTER/认证生效；已经成立的注册不会被主动踢掉，
  需要等过期或手工清理；
- directory 请求每次都查 MySQL，当前没有缓存。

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

同时绑定 dialplan 和 directory：

```xml
<configuration name="xml_curl.conf" description="cURL XML Gateway">
  <bindings>
    <binding name="opencc">
      <param name="gateway-url"
             value="http://192.168.6.76:32180/fs/xml"
             bindings="dialplan directory"/>
      <param name="timeout" value="5"/>
    </binding>
  </bindings>
</configuration>
```

切换前先把现有分机写入 `devices` 表，否则会无法注册。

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
# directory
curl -X POST \
  -d "section=directory&domain=ssa.dialme.cn&user=15626585645" \
  http://192.168.6.76:32180/fs/xml

# dialplan
curl -X POST \
  -d "section=dialplan&Hunt-Context=opencc&domain=ssa.dialme.cn" \
  http://192.168.6.76:32180/fs/xml
```

directory 应返回 `<section name="directory">`，dialplan 应返回 `opencc` context。

测试注册：

```bash
pjsua --id 'sip:15626585645@ssa.dialme.cn' \
  --registrar 'sip:192.168.9.199:5060' \
  --realm '*' --username 15626585645 --password '<password>' \
  --local-port 5062 --null-audio
```

测试呼叫：

```bash
fs_cli -x "originate {origination_caller_id_number=1000}loopback/9999 &park()"
```

## 回滚

备份文件：

- `/apps/simulate/conf/autoload_configs/xml_curl.conf.xml.bak.20261208`
- `/apps/simulate/conf/autoload_configs/xml_curl.conf.xml.bak.20261207`
- `/apps/simulate/conf/dialplan/default.xml.bak.20261207b`

回滚 directory 时，把 binding 改回 `bindings="dialplan"`，然后执行：

```bash
fs_cli -x "reload mod_xml_curl"
fs_cli -x "reloadxml"
```

静态 directory 文件保留在 `/apps/simulate/conf/directory/default/`，可作为回退。
