# cert-manager DNS01 Webhook 完整流程

本文说明 cert-manager 如何驱动 DNS-01 webhook，以及本仓库中每个 webhook 被调用时的行为。
共享逻辑位于 [`pkg/webhook`](../pkg/webhook/txt.go)；每个 provider 只需在自己的 `store.go`
中实现 `List`、`Create` 和 `Delete`。

## 整体概览

```
Certificate          （用户声明所需证书）
    ↓
CertificateRequest   （cert-manager 内部创建）
    ↓
Order                （向 ACME CA 发起订单）
    ↓
Challenge × N        （每个域名对应一个）
```

例如 `dnsNames: [example.com, *.example.com]` 会产生 **两个** Challenge，每个域名各一个。
两者使用同一个记录名 `_acme-challenge.example.com`，但值 **不同**（见[原因](#为什么只新增按值删除)）。

---

## Challenge 生命周期

```
pending → processing → valid
                    ↘ invalid
```

| 状态 | 含义 |
|------|------|
| `pending` | 等待处理 |
| `processing` | 已调用 Present，自检进行中 |
| `valid` | ACME 服务器已确认 TXT 记录 |
| `invalid` | 验证失败（过期或出错） |

---

## 分步流程

### 1. Present

cert-manager 调用 webhook 的 `Present` 方法。

```
cert-manager → webhook Present()
    → webhook.EnsurePresent
        → store.List   （_acme-challenge.<domain> 上的 TXT 记录）
        → 值已存在？ → 返回 nil
        → 否则 store.Create （_acme-challenge.<domain>  TXT  <key>）
```

- 同一个 Challenge 可能被调用 **多次**
- 每次自检失败都可能再次触发 `Present`
- Present 是幂等的：重复调用会找到该值，不会新建任何记录

### 2. 自检（传播检查）

cert-manager 轮询 DNS，直到 TXT 记录传播完成。

```
cert-manager → 递归 DNS 查询
    → _acme-challenge.<domain> TXT ?
        ├── 找到且值匹配 → 通过 → 通知 ACME 服务器
        └── 未找到 / 不匹配 → 等待 → 重试（可能再次调用 Present）
```

轮询间隔随重试次数递增（退避）。
DNS 传播可能需要几秒到几分钟，取决于 provider 的 TTL 和域名服务器缓存。

### 3. ACME 验证

自检通过后，cert-manager 通知 ACME 服务器进行验证。

```
cert-manager → ACME 服务器：请验证 _acme-challenge.<domain>
    → ACME 服务器向权威 DNS 查询
        ├── 找到 TXT 且匹配 → Challenge valid ✓
        └── 未找到          → Challenge invalid ✗
```

### 4. CleanUp

Challenge 进入 `valid` 或 `invalid` 后，cert-manager 调用 `CleanUp`。

```
cert-manager → webhook CleanUp()
    → webhook.EnsureAbsent
        → store.List   （_acme-challenge.<domain> 上的 TXT 记录）
        → 对每条值等于 <key> 的记录调用 store.Delete
```

- **CleanUp 只在 Challenge 有结果后才会被调用**
- 如果 Challenge 一直停在 `pending`/`processing`，CleanUp 永远不会被调用，
  它的 TXT 记录会留在 DNS provider 上

### 5. 证书签发

所有 Challenge 都为 `valid` 后，Order 完成，签发的证书存入 `spec.secretName`
指定的 Secret。

---

## 契约

每个 provider 都调用 [`EnsurePresent` 和 `EnsureAbsent`](../pkg/webhook/txt.go)。对同一个
`(zone, name)`，它们保证：

| | `Present` → `EnsurePresent` | `CleanUp` → `EnsureAbsent` |
|---|---|---|
| 作用 | 新增一条带该值的 TXT 记录 | 删除所有值匹配的 TXT 记录 |
| 值已存在 | 不新建，返回 `nil` | 不适用 |
| 无匹配 | 调用 `Create` | 不删除任何记录，返回 `nil` |
| 同名下的其他值 | 从不触碰（不更新、不删除） | 从不触碰 |
| provider 返回"重复" | `ErrRecordExists`，视为成功 | 不适用 |
| provider 返回"不存在" | 不适用 | 视为成功 |
| 幂等 | 是 | 是 |

- 比较前两侧的值都经过 `NormalizeTXTValue`（去掉首尾空白和一对外层引号）。
- `EnsureAbsent` 在某次删除失败后继续处理其余记录，最后一并返回所有失败。
- 记录名用 `HostMatches` 匹配，接受相对主机名、`@` 或绝对名称，不区分大小写。

### 重试与超时

| 限制 | 取值 | 位置 |
|---|---|---|
| 每次 API 调用的尝试次数 | 共 4 次（`DefaultPolicy`） | [`retry.go`](../pkg/webhook/retry.go) |
| 退避 | 完全抖动（full jitter）：第 *n* 次重试前的等待时间在 `[0, min(8 s, 0.5 s·2^(n-1))]` 内均匀分布 | [`retry.go`](../pkg/webhook/retry.go) |
| 会重试的情况 | HTTP 429、500、502、503、504（`IsRetryableStatus`）、传输错误、provider 的限流错误码 | 各 provider 的 `client.go` / `caller.go` |
| 每次调用 | 30 s（`CallTimeout`、`WithCallTimeout`） | [`timeout.go`](../pkg/webhook/timeout.go) |
| 每次 Present / CleanUp | 45 s，包含所有重试 | 各 provider 的 `solver.go` |

其他错误（凭据错误、参数无效）立即返回，不重试。

---

## 为什么只新增、按值删除

一张同时包含 `example.com` 和 `*.example.com` 的证书会产生两个 Challenge。两者都需要在
**同一个** 名称 `_acme-challenge.example.com` 上放一条 TXT 记录，各自的值不同：

```
_acme-challenge.example.com  TXT  "value-for-example.com"
_acme-challenge.example.com  TXT  "value-for-*.example.com"
```

cert-manager 独立地、以任意顺序为它们执行 Present 和 CleanUp。

- **按名称更新**（覆盖已有记录）：第二次 `Present` 替换了第一个值，第一个 Challenge 验证失败。
- **按名称删除**（删除该名称下的所有记录）：先完成的 Challenge 会删掉另一个仍在验证中的记录。

只新增、只删除值匹配的记录，两种顺序都能正常工作。

---

## Provider 对比

依据各 provider 的 `store.go`。"客户端再过滤"指服务端返回的每条记录都会在客户端再检查一次：
类型为 `TXT` 且通过 `HostMatches`。服务端的名称过滤从不单独被信任。

| Provider | List（服务端过滤 → 客户端） | 分页 | Create：重复 | Delete：已不存在 |
|---|---|---|---|---|
| **alidns**（[store.go](../webhooks/alidns/alidns/store.go)） | `DescribeDomainRecords`，`KeyWord` = RR、`SearchMode=EXACT`、`TypeKeyWord=TXT`（EXACT 模式下 API 会忽略该参数）→ 客户端再过滤 | `PageSize` 500，`PageNumber` 递增直到 `TotalCount` | `AddDomainRecord` → `DomainRecordDuplicate` → `ErrRecordExists` | `DeleteDomainRecord` 按记录 ID → `DomainRecordNotBelongToUser` → `nil` |
| **namesilo**（[store.go](../webhooks/namesilo/namesilo/store.go)） | `dnsListRecords`（整个 zone，无服务端过滤）→ 客户端再过滤；host 可能是相对名或绝对名 | 无：一次调用返回整个 zone | `dnsAddRecord` → 回复码 280 → 重新列出；值存在 → `ErrRecordExists` | `dnsDeleteRecord` 按 `rrid` → 回复码 280 → 重新列出；ID 已不存在 → `nil` |
| **spaceship**（[store.go](../webhooks/spaceship/spaceship/store.go)） | GET 记录（无类型或名称过滤）→ 客户端再过滤；zone 返回 404 → 空列表 | `take` 500，`skip` 按实际返回条数递增，直到 `total` | PUT 时 `force: false`；完全相同的记录只会更新 TTL，因此不存在重复错误 | DELETE 只发送一项 `{TXT, name, value}` → 404 → `nil` |
| **tencent**（[store.go](../webhooks/tencent/dnspod/store.go)） | `DescribeRecordList`，`Subdomain`、`RecordType=TXT` → 客户端再过滤；`ResourceNotFound.NoDataOfRecord` → 空列表 | `Limit` 3000，`Offset` 递增直到 `TotalCount` | `CreateRecord` → `InvalidParameter.DomainRecordExist` → `ErrRecordExists` | `DeleteRecord` 按记录 ID → `InvalidParameter.RecordIdInvalid` 或 `ResourceNotFound.NoDataOfRecord` → `nil` |
| **volcengine**（[store.go](../webhooks/volcengine/volcengine/store.go)） | 先用 `ListZones`（精确名称）查一次 zone ID，再调用 `ListRecords`，`Host`、`Type=TXT`、`SearchMode=exact` → 客户端再过滤 | `PageSize` 100，`PageNumber` 递增直到 `TotalCount` | `CreateRecord` → `ErrDBDuplicated` → `ErrRecordExists` | `DeleteRecord` 按记录 ID → `ErrDBNotFound` → `nil` |

### v1.1.0 之前

alidns、namesilo、spaceship 和 tencent 在 v1.0.0 及更早版本中违反了契约：值不同时，`Present`
会覆盖该名称下的第一条 TXT 记录（`UpdateDomainRecord`、`dnsUpdateRecord`、`ModifyRecord`、
spaceship 的 `force: true`）；`CleanUp` 会删除该名称下的所有 TXT 记录而不看值（alidns 则在第一条
匹配后就停止）。多数还只读取第一页记录。完整清单见
[SPEC-legacy-provider-fixes.md](spec/SPEC-legacy-provider-fixes.md)。

---

## 常见故障场景

### "already exists" 循环

**原因**：Present 在记录已存在时返回错误。
**后果**：Challenge 停在 `processing`，CleanUp 永远不被调用，记录不断堆积。
**现状**：`EnsurePresent` 先列出记录，值已存在时返回 `nil`；provider 的重复错误映射为
`ErrRecordExists`，视为成功。

### CleanUp 中出现 "record not found"

**原因**：provider API 存在延迟；刚列出的记录在 `Delete` 执行时已被删除，或重复的 CleanUp
找不到任何记录。
**现状**：每个 store 都把 provider 的"不存在"响应映射为 `nil`，且没有值匹配时 `EnsureAbsent`
返回 `nil`。CleanUp 是幂等的。

### 另一张证书的记录消失

**原因**：webhook 按名称更新或删除记录（见[原因](#为什么只新增按值删除)）。
**现状**：只有值完全匹配的记录才会被删除。如果仍然发生，检查是否有另一个 solver（或手工脚本）
在写同一个名称。

### 重试后仍然报错

**原因**：provider API 正在限流或出错，4 次带退避的尝试都未成功，或者 45 s 预算先耗尽。
**后果**：Present 或 CleanUp 返回错误；cert-manager 稍后重试。
**排查**：在 `LOG_LEVEL=debug` 下，webhook 日志会显示每次尝试及其错误。

### DNS 传播超时

**原因**：DNS TTL 过高，或域名服务器更新缓慢。
**后果**：自检持续失败，Present 被反复调用。
**解决**：为 `_acme-challenge` 记录使用较低的 TTL；确保 webhook 使用正确的 zone
（不是 `com.`，而是 `example.com.`）。

### 通配记录应答 `_acme-challenge`

**原因**：zone 中有 `*` CNAME（或其他通配记录）覆盖了 `_acme-challenge.<domain>`。部分 DNS
provider 会通过通配记录应答 `_acme-challenge` 查询，递归解析器也可能缓存该应答，
因此看不到 webhook 创建的记录。
**后果**：即使 provider 上 TXT 记录已存在，传播检查仍然失败。
**解决**：删除该通配记录，或缩小其范围，使其不覆盖 `_acme-challenge` 名称。

### webhook 配置中的 zone 错误

**原因**：ClusterIssuer 的 `solverConfig` 未指定 `selector.dnsZones`，
cert-manager 解析到了上级 zone（如 `com.`）。
**后果**：webhook 用错误的域名调用 API，被 provider 拒绝。
**解决**：在 ClusterIssuer 中显式添加 `dnsZones` 选择器。

```yaml
solvers:
  - dns01:
      webhook:
        groupName: acme.example.com
        solverName: namesilo
        config:
          apiKey:
            name: namesilo-secret
            key: apiKey
    selector:
      dnsZones:
        - example.com
```
