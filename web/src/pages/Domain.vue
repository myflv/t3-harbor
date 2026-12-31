<script setup>
import { computed, reactive, ref } from 'vue'
import {
  applyDNSRecords,
  checkAccess as runAccessCheck,
  daysLeft as calcDaysLeft,
  fmtDateTime,
  issueCertificate,
  openConfirm,
  regenerateSelfSigned,
  saveACME,
  saveDomain,
  state,
  toast,
  uploadCertificate,
} from '../store.js'

const settings = computed(() => state.settings)
const tls = computed(() => state.settings?.tls || null)
const savedProvider = computed(() => state.settings?.acme?.provider || '')
const acmeConfigured = computed(() => state.settings?.acmeConfigured || {})

// ---------- Domain & DNS ----------
const domainForm = reactive({
  domain: state.settings?.domain || '',
  publicPort: state.settings?.publicPort || '',
  scheme: state.settings?.scheme || 'https',
  ipv4: state.settings?.ipv4 || '',
  ipv6: state.settings?.ipv6 || '',
})
const domainBusy = ref(false)
const domainError = ref('')

const check = ref(null)
const checkBusy = ref(false)
const checkError = ref('')

const dnsApplyBusy = ref(false)
const dnsApplyError = ref('')
const applyResult = ref(null)

const modeLabel = computed(() => {
  const m = tls.value?.mode
  if (m === 'custom') return '已上传'
  if (m === 'acme') return 'ACME'
  return '自签'
})

const certPercent = computed(() => {
  const t = tls.value
  if (!t) return 0
  const start = new Date(t.notBefore).getTime()
  const end = new Date(t.notAfter).getTime()
  if (!start || !end || end <= start) return 0
  const now = Date.now()
  return Math.max(0, Math.min(100, ((now - start) / (end - start)) * 100))
})

async function submitDomainDNS() {
  if (domainBusy.value) return
  if (acmeForm.email && !acmeForm.email.includes('@')) {
    domainError.value = 'ACME 邮箱格式不正确'
    return
  }
  domainBusy.value = true
  domainError.value = ''
  try {
    const next = await saveDomain(
      domainForm.domain.trim().toLowerCase(),
      domainForm.publicPort,
      domainForm.ipv4.trim(),
      domainForm.ipv6.trim(),
      domainForm.scheme,
    )
    domainForm.domain = next.domain
    domainForm.publicPort = next.publicPort || ''
    domainForm.scheme = next.scheme || 'https'
    domainForm.ipv4 = next.ipv4 || ''
    domainForm.ipv6 = next.ipv6 || ''
    await saveACME(acmePayload())
    for (const f of allSecretFields) acmeForm.secrets[f.key] = ''
    check.value = null
    applyResult.value = null
    toast(next.domain ? '域名与 DNS 配置已保存' : '已保存')
  } catch (err) {
    domainError.value = err?.message || '保存失败'
  } finally {
    domainBusy.value = false
  }
}

async function runCheck() {
  if (checkBusy.value) return
  checkBusy.value = true
  checkError.value = ''
  try {
    check.value = await runAccessCheck()
  } catch (err) {
    checkError.value = err?.message || '检查失败'
  } finally {
    checkBusy.value = false
  }
}

async function doApplyDNS() {
  if (dnsApplyBusy.value) return
  dnsApplyBusy.value = true
  dnsApplyError.value = ''
  try {
    const res = await applyDNSRecords()
    applyResult.value = res
    check.value = null
    if (res.ok) {
      toast('解析记录已写入')
    } else {
      toast(res.records?.some((r) => r.ok) ? '部分记录写入失败，请查看结果' : '解析记录写入失败')
    }
  } catch (err) {
    dnsApplyError.value = err?.message || '写入解析记录失败'
  } finally {
    dnsApplyBusy.value = false
  }
}

// ---------- TLS ----------
const showUpload = ref(false)
const uploadCert = ref('')
const uploadKey = ref('')
const uploadBusy = ref(false)
const uploadError = ref('')

const regenerating = ref(false)
async function doRegenerate() {
  if (regenerating.value) return
  regenerating.value = true
  try {
    await regenerateSelfSigned()
    toast('已重新生成自签证书')
  } catch (err) {
    toast(err?.message || '重新生成失败')
  } finally {
    regenerating.value = false
  }
}

function confirmRegenerate() {
  openConfirm({
    title: '重新生成自签证书',
    message: '将按当前访问域名重新签发一张自签证书，正在连接的浏览器需要重新信任新证书。',
    confirmText: '重新生成',
    onConfirm: doRegenerate,
  })
}

async function submitUpload() {
  if (uploadBusy.value) return
  if (!uploadCert.value.trim() || !uploadKey.value.trim()) {
    uploadError.value = '请同时粘贴证书链和私钥（PEM 格式）'
    return
  }
  uploadBusy.value = true
  uploadError.value = ''
  try {
    await uploadCertificate(uploadCert.value, uploadKey.value)
    uploadCert.value = ''
    uploadKey.value = ''
    showUpload.value = false
    toast('证书已上传并启用')
  } catch (err) {
    uploadError.value = err?.message || '上传失败'
  } finally {
    uploadBusy.value = false
  }
}

// ---------- DNS providers & ACME ----------
const providerOptions = [
  { value: '', label: '不启用（仅自签或上传证书）' },
  { value: 'tencentcloud', label: '腾讯云 DNSPod' },
  { value: 'cloudflare', label: 'Cloudflare' },
  { value: 'aliyun', label: '阿里云 DNS' },
  { value: 'huawei', label: '华为云 DNS' },
  { value: 'route53', label: 'AWS Route 53' },
  { value: 'hook', label: '自定义 Hook 命令' },
]

const providerFields = {
  tencentcloud: [
    { key: 'tencentSecretId', label: 'SecretId', type: 'text', placeholder: 'AKID…' },
    { key: 'tencentSecretKey', label: 'SecretKey', type: 'password', placeholder: '腾讯云 API 密钥' },
  ],
  cloudflare: [
    { key: 'cloudflareToken', label: 'API Token', type: 'password', placeholder: '具备 Zone.DNS 编辑权限的令牌' },
  ],
  aliyun: [
    { key: 'aliyunAccessKeyId', label: 'AccessKey ID', type: 'text', placeholder: 'LTAI…' },
    { key: 'aliyunAccessKeySecret', label: 'AccessKey Secret', type: 'password', placeholder: '阿里云 AccessKey Secret' },
  ],
  huawei: [
    { key: 'huaweiAccessKey', label: 'Access Key', type: 'text', placeholder: '华为云 Access Key' },
    { key: 'huaweiSecretKey', label: 'Secret Key', type: 'password', placeholder: '华为云 Secret Key' },
    { key: 'huaweiProjectId', label: 'Project ID（企业子项目可选）', type: 'text', placeholder: '留空使用默认项目', configKey: true },
  ],
  route53: [
    { key: 'route53AccessKey', label: 'Access Key ID', type: 'text', placeholder: 'AKIA…' },
    { key: 'route53SecretKey', label: 'Secret Access Key', type: 'password', placeholder: 'AWS Secret Access Key' },
    { key: 'route53Region', label: 'Region', type: 'text', placeholder: 'us-east-1', plain: true, configKey: true },
  ],
  hook: [],
}

const acmeForm = reactive({
  provider: state.settings?.acme?.provider || '',
  email: state.settings?.acme?.email || '',
  directoryUrl: state.settings?.acme?.directoryUrl || '',
  autoRenew: state.settings?.acme?.autoRenew ?? true,
  route53Region: state.settings?.acme?.route53Region || 'us-east-1',
  huaweiProjectId: state.settings?.acme?.huaweiProjectId || '',
  secrets: {},
})

const allSecretFields = []
for (const key of Object.keys(providerFields)) {
  for (const f of providerFields[key]) {
    if (!f.configKey) allSecretFields.push(f)
  }
}
allSecretFields.push({ key: 'hookCommand', label: 'Hook 命令', type: 'textarea' })

const activeFields = computed(() => providerFields[acmeForm.provider] || [])

function secretPlaceholder(field) {
  if (acmeConfigured.value[field.key]) return '已保存，留空保持不变（输入 __clear__ 清除）'
  return field.placeholder || ''
}

const acmeBusy = ref(false)
const acmeError = ref('')
const issueBusy = ref(false)
const issueError = ref('')

function acmePayload() {
  const payload = {
    provider: acmeForm.provider,
    email: acmeForm.email.trim(),
    directoryUrl: acmeForm.directoryUrl.trim(),
    autoRenew: acmeForm.autoRenew,
    route53Region: (acmeForm.route53Region || '').trim(),
    huaweiProjectId: (acmeForm.huaweiProjectId || '').trim(),
  }
  for (const f of allSecretFields) {
    const v = (acmeForm.secrets[f.key] || '').trim()
    if (v) payload[f.key] = v
  }
  return payload
}

async function submitACME() {
  if (acmeBusy.value) return
  if (acmeForm.email && !acmeForm.email.includes('@')) {
    acmeError.value = 'ACME 邮箱格式不正确'
    return
  }
  acmeBusy.value = true
  acmeError.value = ''
  try {
    await saveACME(acmePayload())
    for (const f of allSecretFields) acmeForm.secrets[f.key] = ''
    toast('ACME 配置已保存')
  } catch (err) {
    acmeError.value = err?.message || '保存失败'
  } finally {
    acmeBusy.value = false
  }
}

async function doIssue() {
  if (issueBusy.value) return
  issueBusy.value = true
  issueError.value = ''
  try {
    await issueCertificate()
    toast('证书已签发并启用')
  } catch (err) {
    issueError.value = err?.message || '申请证书失败'
  } finally {
    issueBusy.value = false
  }
}

function confirmIssue() {
  openConfirm({
    title: '申请 Let’s Encrypt 证书',
    message: `将通过 ${providerLabel(savedProvider.value)} 添加 _acme-challenge TXT 记录完成 DNS-01 验证，通常需要 1–3 分钟，请保持页面打开。`,
    confirmText: '开始申请',
    onConfirm: doIssue,
  })
}

function providerLabel(value) {
  return providerOptions.find((p) => p.value === value)?.label || value
}

const dnsHint = computed(() => {
  const d = settings.value?.domain || 'example.com'
  return {
    console: `connect.${d}`,
    wildcard: `*.${d}`,
    envExample: `box1.${d}`,
  }
})

// Rows shown in the DNS records card. Uses saved settings so the values match
// what the Hub will actually write; falls back to placeholders before saving.
const recordRows = computed(() => {
  const s = settings.value
  if (!s?.domain) return []
  const rows = []
  const hosts = [
    { host: `connect.${s.domain}`, wildcard: false },
    { host: `*.${s.domain}`, wildcard: true },
  ]
  for (const h of hosts) {
    if (s.ipv4) rows.push({ host: h.host, type: 'A', value: s.ipv4, wildcard: h.wildcard })
    if (s.ipv6) rows.push({ host: h.host, type: 'AAAA', value: s.ipv6, wildcard: h.wildcard })
  }
  if (rows.length === 0) {
    for (const h of hosts) rows.push({ host: h.host, type: 'A / AAAA', value: '你的服务器 IP', wildcard: h.wildcard, placeholder: true })
  }
  return rows
})

function recordCheck(row) {
  if (!check.value || row.placeholder) return null
  const list = check.value.records || []
  return list.find((r) => r.fqdn === row.host && r.type === row.type && r.value === row.value) || null
}

const canAutoApply = computed(() => {
  const s = settings.value
  return !!(s?.domain && savedProvider.value && (s.ipv4 || s.ipv6))
})
const providerDirty = computed(() => acmeForm.provider !== savedProvider.value)
</script>

<template>
  <div class="page active">
    <div class="page-head">
      <div class="page-head-text">
        <h1>域名管理</h1>
        <p>在一个地方配置访问域名、端口、服务器地址与 DNS 云平台账号。同一套 DNS 账号既用于自动写入解析记录，也用于申请 ACME 证书。</p>
      </div>
      <div class="page-head-actions">
        <button class="btn" type="button" :disabled="checkBusy || !settings?.domain" @click="runCheck">
          <svg class="ic"><use href="#i-shield" /></svg>{{ checkBusy ? '检查中…' : '运行访问检查' }}
        </button>
      </div>
    </div>

    <div v-if="!settings?.domain" class="callout">
      <svg class="ic"><use href="#i-alert" /></svg>
      <div class="callout-body">
        <strong>尚未配置访问域名</strong>
        <span>环境暂时无法通过子域名访问，配对链接也无法生成。请在下方填写访问域名（如 <code>t3.100172.xyz</code>）与服务器 IP，并配置 DNS 服务商账号后一键写入解析记录。</span>
      </div>
    </div>

    <div v-if="settings?.scheme === 'http'" class="callout">
      <svg class="ic"><use href="#i-alert" /></svg>
      <div class="callout-body">
        <strong>当前使用 HTTP 访问</strong>
        <span>控制台与环境链接使用 <code>http://</code>，不需要证书和云平台 DNS 账号；TLS / ACME 配置已暂时隐藏，切换回 HTTPS 并保存后恢复。</span>
      </div>
    </div>

    <div class="grid two-one">
      <div class="card">
        <div class="card-head">
          <div class="card-title">
            <h2>域名与 DNS</h2>
            <p>填写域名、对外端口和本机公网 IP；选择云平台并填写 DNS 账号（如腾讯云 SecretId / SecretKey）。</p>
          </div>
        </div>
        <form class="card-pad" novalidate @submit.prevent="submitDomainDNS">
          <div class="form-grid">
            <label class="field" style="margin-top: 0">
              <span class="field-label">访问域名</span>
              <input
                v-model="domainForm.domain"
                class="input"
                type="text"
                placeholder="例如：t3.100172.xyz"
                autocomplete="off"
                spellcheck="false"
              />
              <span class="field-hint">留空表示暂不启用子域名访问。本机测试可使用 <code class="inline-code">localhost</code>。</span>
            </label>
            <label class="field" style="margin-top: 0">
              <span class="field-label">对外端口</span>
              <input
                v-model="domainForm.publicPort"
                class="input"
                type="text"
                inputmode="numeric"
                placeholder="留空使用监听端口"
                autocomplete="off"
              />
              <span class="field-hint">生成链接时使用（如 <code class="inline-code">:7443</code>）；留空或 0 表示跟随 Hub 监听端口，443 会省略端口号。</span>
            </label>
          </div>

          <div class="form-grid">
            <label class="field" style="margin-top: 0">
              <span class="field-label">访问协议</span>
              <select v-model="domainForm.scheme" class="input">
                <option value="https">HTTPS（推荐，使用证书）</option>
                <option value="http">HTTP（无需证书，适合内网或直连）</option>
              </select>
              <span class="field-hint">HTTPS 使用证书（自签 / 上传 / ACME）；HTTP 模式无需云平台 DNS 账号，保存后链接立即使用 <code class="inline-code">http://</code>。</span>
            </label>
            <label class="field" style="margin-top: 0">
              <span class="field-label">DNS 服务商</span>
              <select v-model="acmeForm.provider" class="input">
                <option v-for="p in providerOptions" :key="p.value" :value="p.value">{{ p.label }}</option>
              </select>
              <span class="field-hint">填写云平台账号（如腾讯云 SecretId / SecretKey），用于自动写入解析记录与申请 ACME 证书；HTTP 模式下可不填。</span>
            </label>
          </div>

          <div class="form-grid">
            <label class="field" style="margin-top: 0">
              <span class="field-label">服务器 IPv4</span>
              <input
                v-model="domainForm.ipv4"
                class="input"
                type="text"
                inputmode="decimal"
                placeholder="例如：203.0.113.10"
                autocomplete="off"
                spellcheck="false"
              />
              <span class="field-hint">用于自动写入 <code class="inline-code">connect</code> 与泛域名的 A 记录。</span>
            </label>
            <label class="field" style="margin-top: 0">
              <span class="field-label">服务器 IPv6（可选）</span>
              <input
                v-model="domainForm.ipv6"
                class="input"
                type="text"
                placeholder="例如：2001:db8::10"
                autocomplete="off"
                spellcheck="false"
              />
              <span class="field-hint">填写后会同时写入 AAAA 记录；不需要 IPv6 可留空。</span>
            </label>
          </div>

          <div v-if="acmeForm.provider !== ''" class="acme-fields" style="margin-top: 4px">
            <div class="form-grid">
              <div v-for="f in activeFields" :key="f.key" class="field" :class="{ 'field-full': f.key === 'route53Region' || f.key === 'huaweiProjectId' }">
                <span class="field-label">{{ f.label }}</span>
                <input
                  v-if="!f.configKey"
                  v-model="acmeForm.secrets[f.key]"
                  class="input"
                  :type="f.type"
                  :placeholder="secretPlaceholder(f)"
                  autocomplete="off"
                  spellcheck="false"
                />
                <input
                  v-else
                  v-model="acmeForm[f.key]"
                  class="input"
                  type="text"
                  :placeholder="f.placeholder"
                  autocomplete="off"
                  spellcheck="false"
                />
                <span v-if="!f.configKey && acmeConfigured[f.key]" class="field-hint">
                  已保存凭据；留空保持不变，输入 <code class="inline-code">__clear__</code> 可清除。
                </span>
              </div>

              <label v-if="acmeForm.provider === 'hook'" class="field">
                <span class="field-label">Hook 命令（通过 <code class="inline-code">sh -c</code> 执行）</span>
                <textarea
                  v-model="acmeForm.secrets.hookCommand"
                  class="input textarea"
                  rows="3"
                  :placeholder="acmeConfigured.hookCommand ? '已保存，留空保持不变（输入 __clear__ 清除）' : '例如：/usr/local/bin/t3harbor-dns-hook.sh'"
                  spellcheck="false"
                ></textarea>
                <span class="field-hint">
                  命令会收到环境变量 <code class="inline-code">T3HARBOR_DNS_ACTION=present|cleanup|upsert</code>、<code class="inline-code">T3HARBOR_DNS_FQDN</code>、<code class="inline-code">T3HARBOR_DNS_VALUE</code>、<code class="inline-code">T3HARBOR_DNS_TYPE</code>（TXT / A / AAAA）。
                </span>
              </label>
            </div>
          </div>

          <div v-if="domainError" class="alert-error" role="alert">{{ domainError }}</div>

          <div class="modal-actions" style="margin-top: 14px">
            <button class="btn btn-primary" type="submit" :disabled="domainBusy">
              {{ domainBusy ? '保存中…' : '保存域名与 DNS 配置' }}
            </button>
          </div>
        </form>

        <ul class="kv">
          <li>
            <span>控制台地址</span>
            <code v-if="settings?.consoleUrl">{{ settings.consoleUrl }}</code>
            <span v-else class="kv-strong">未配置</span>
          </li>
          <li>
            <span>环境地址示例</span>
            <code v-if="settings?.envExample">{{ settings.envExample }}</code>
            <span v-else class="kv-strong">未配置</span>
          </li>
          <li>
            <span>DNS 账号状态</span>
            <span v-if="savedProvider" class="badge ok"><span class="dot ok"></span>{{ providerLabel(savedProvider) }}</span>
            <span v-else class="badge warn"><span class="dot warn"></span>未配置</span>
          </li>
        </ul>
      </div>

      <div class="card">
        <div class="card-head">
          <div class="card-title">
            <h2>TLS 证书</h2>
            <p>当前生效的证书与有效期</p>
          </div>
          <span class="badge" :class="tls?.mode === 'selfsigned' ? 'warn' : 'ok'">{{ modeLabel }}</span>
        </div>
        <div v-if="tls" class="cert-block">
          <div class="cert-domain">
            <code v-for="d in tls.domains" :key="d" style="margin-right: 6px">{{ d }}</code>
          </div>
          <div class="cert-meta">
            <span>签发方 <strong>{{ tls.issuer || '—' }}</strong></span>
            <span><strong>{{ tls.daysLeft ?? calcDaysLeft(tls.notAfter) }}</strong> 天后到期</span>
          </div>
          <div class="hub-progress"><span :style="{ width: certPercent + '%' }"></span></div>
          <div class="cert-meta" style="margin-top: 6px">
            <span>{{ fmtDateTime(tls.notBefore) }} 生效</span>
            <span>{{ fmtDateTime(tls.notAfter) }} 到期</span>
          </div>
        </div>
        <div v-if="tls?.lastError" class="alert-error" style="margin: 0 18px 12px">{{ tls.lastError }}</div>

        <div v-if="settings?.scheme === 'http'" class="note-inline" style="margin-top: 4px">
          <svg class="ic"><use href="#i-shield" /></svg>
          <span>当前为 HTTP 访问模式，不使用 TLS 证书；切回 HTTPS 并保存后下面这张证书立即生效。</span>
        </div>
        <div v-else-if="tls?.mode === 'selfsigned'" class="note-inline" style="margin-top: 4px">
          <svg class="ic"><use href="#i-shield" /></svg>
          <span>自签证书仅适合本地或内网验证；浏览器会提示不受信任。可上传已有证书，或用下方 ACME 自动签发。</span>
        </div>

        <div class="card-pad btn-row" style="padding-top: 8px">
          <button class="btn" type="button" :disabled="regenerating" @click="confirmRegenerate">
            <svg class="ic"><use href="#i-refresh" /></svg>{{ regenerating ? '生成中…' : '重新生成自签证书' }}
          </button>
          <button class="btn" type="button" @click="showUpload = !showUpload">
            <svg class="ic"><use href="#i-key" /></svg>{{ showUpload ? '收起上传表单' : '上传证书' }}
          </button>
        </div>

        <form v-if="showUpload" class="card-pad upload-form" novalidate @submit.prevent="submitUpload">
          <label class="field" style="margin-top: 0">
            <span class="field-label">证书链（PEM）</span>
            <textarea v-model="uploadCert" class="input textarea" rows="4" placeholder="-----BEGIN CERTIFICATE-----&#10;…" spellcheck="false"></textarea>
          </label>
          <label class="field">
            <span class="field-label">私钥（PEM，不会通过 API 返回）</span>
            <textarea v-model="uploadKey" class="input textarea" rows="4" placeholder="-----BEGIN PRIVATE KEY-----&#10;…" spellcheck="false"></textarea>
          </label>
          <p class="modal-note" style="margin-top: 8px">
            证书必须未过期，且覆盖 <code class="inline-code">connect.{{ settings?.domain || '你的域名' }}</code>（通常需要 <code class="inline-code">*.{{ settings?.domain || '你的域名' }}</code> 泛域名证书）。
          </p>
          <div v-if="uploadError" class="alert-error" role="alert">{{ uploadError }}</div>
          <div class="modal-actions" style="margin-top: 12px">
            <button class="btn" type="button" :disabled="uploadBusy" @click="showUpload = false">取消</button>
            <button class="btn btn-primary" type="submit" :disabled="uploadBusy">
              {{ uploadBusy ? '校验并启用中…' : '上传并启用' }}
            </button>
          </div>
        </form>
      </div>
    </div>

    <div class="card">
      <div class="card-head">
        <div class="card-title">
          <h2>DNS 解析记录</h2>
          <p>以下记录必须解析到本服务器。保存域名、服务器 IP 与 DNS 账号后，可直接一键写入；也可以手动在 DNS 服务商处添加。</p>
        </div>
        <span class="badge" :class="canAutoApply ? 'ok' : ''">
          {{ canAutoApply ? '可自动写入 · ' + providerLabel(savedProvider) : '手动配置' }}
        </span>
      </div>

      <div class="card-pad">
        <div v-if="!settings?.domain" class="field-hint" style="margin-top: 0">保存访问域名后，这里会列出需要配置的解析记录。</div>
        <div v-else class="check-panel" style="margin: 0">
          <div v-for="row in recordRows" :key="row.host + row.type" class="access-row">
            <span class="dns-rec">
              <span class="badge">{{ row.type }}</span>
              <code class="inline-code">{{ row.host }}</code>
              <span class="dim">→</span>
              <code class="inline-code">{{ row.value }}</code>
            </span>
            <span v-if="row.placeholder" class="badge warn"><span class="dot warn"></span>待填写服务器 IP</span>
            <span v-else-if="recordCheck(row)" class="badge" :class="recordCheck(row).ok ? 'ok' : 'warn'">
              <span class="dot" :class="recordCheck(row).ok ? 'ok' : 'warn'"></span>{{ recordCheck(row).ok ? '已生效' : '未生效' }}
            </span>
            <span v-else class="dim">待检查</span>
          </div>
        </div>

        <div class="btn-row" style="margin-top: 14px">
          <button
            class="btn btn-primary"
            type="button"
            :disabled="dnsApplyBusy || !canAutoApply || providerDirty"
            :title="!savedProvider ? '请先选择 DNS 服务商并填写云平台账号，保存后再写入' : !settings?.ipv4 && !settings?.ipv6 ? '请先填写服务器 IPv4 或 IPv6 并保存' : providerDirty ? '上方 DNS 配置已修改，请先保存' : ''"
            @click="doApplyDNS"
          >
            <svg class="ic"><use href="#i-refresh" /></svg>{{ dnsApplyBusy ? '正在写入…' : '自动写入解析记录' }}
          </button>
          <button class="btn" type="button" :disabled="checkBusy || !settings?.domain" @click="runCheck">
            <svg class="ic"><use href="#i-shield" /></svg>{{ checkBusy ? '检查中…' : '运行访问检查' }}
          </button>
        </div>
        <p v-if="!savedProvider && settings?.domain" class="field-hint" style="margin-top: 8px">
          自动写入需要在「域名与 DNS」中选择服务商（如腾讯云 DNSPod）并填写账号凭据；手动添加记录时无需配置账号。
        </p>
        <p v-else-if="providerDirty && settings?.domain" class="field-hint" style="margin-top: 8px">
          上方选择的 DNS 服务商尚未保存，保存后才能自动写入解析记录。
        </p>

        <div v-if="dnsApplyError" class="alert-error" role="alert" style="margin-top: 10px">{{ dnsApplyError }}</div>
        <div v-if="applyResult" class="check-panel" style="margin-top: 12px">
          <div v-for="r in applyResult.records" :key="r.fqdn + r.type" class="access-row">
            <span class="dns-rec">
              <span class="badge">{{ r.type }}</span>
              <code class="inline-code">{{ r.fqdn }}</code>
              <span class="dim">→</span>
              <code class="inline-code">{{ r.value }}</code>
            </span>
            <span class="badge" :class="r.ok ? 'ok' : 'bad'">
              <span class="dot" :class="r.ok ? 'ok' : 'bad'"></span>{{ r.ok ? '已写入' : (r.error || '写入失败') }}
            </span>
          </div>
        </div>

        <div v-if="checkError" class="alert-error" role="alert" style="margin-top: 10px">{{ checkError }}</div>
        <div v-if="check" class="check-panel" style="margin-top: 12px">
          <div class="access-row">
            <span>控制台域名解析</span>
            <span v-if="check.resolved?.length" class="badge ok"><span class="dot ok"></span>{{ check.resolved.join(', ') }}</span>
            <span v-else class="badge warn"><span class="dot warn"></span>未解析</span>
          </div>
          <div class="access-row">
            <span>泛域名解析（{{ dnsHint.wildcard }}）</span>
            <span class="badge" :class="check.wildcard ? 'ok' : 'warn'">
              <span class="dot" :class="check.wildcard ? 'ok' : 'warn'"></span>{{ check.wildcard ? '正常' : '未解析' }}
            </span>
          </div>
          <div class="access-row">
            <span>当前证书覆盖访问域名</span>
            <span class="badge" :class="check.tlsCoversDomain ? 'ok' : 'warn'">
              <span class="dot" :class="check.tlsCoversDomain ? 'ok' : 'warn'"></span>{{ check.tlsCoversDomain ? '是' : '否' }}
            </span>
          </div>
          <div class="access-row">
            <span>样例环境地址</span>
            <code v-if="check.envExample" class="inline-code">{{ check.envExample }}</code>
            <span v-else>未配置域名</span>
          </div>
        </div>
      </div>
    </div>

    <div v-if="settings?.scheme !== 'http'" class="card">
      <div class="card-head">
        <div class="card-title">
          <h2>ACME 自动签发（DNS-01）</h2>
          <p>使用上方配置的 DNS 服务商账号添加 <code class="inline-code">_acme-challenge</code> 记录，签发覆盖主域名与泛域名的 Let’s Encrypt 证书；到期前 30 天自动续期。</p>
        </div>
        <span class="badge" :class="savedProvider ? 'ok' : ''">{{ savedProvider ? '已配置 · ' + providerLabel(savedProvider) : '未启用' }}</span>
      </div>

      <form class="card-pad" novalidate @submit.prevent="submitACME">
        <div v-if="!savedProvider" class="callout" style="margin: 0 0 14px">
          <svg class="ic"><use href="#i-alert" /></svg>
          <div class="callout-body">
            <strong>尚未配置 DNS 服务商账号</strong>
            <span>请先在上方「域名与 DNS」中选择服务商（例如腾讯云 DNSPod）并填写 SecretId / SecretKey，保存后再申请证书。</span>
          </div>
        </div>

        <div class="form-grid">
          <label class="field" style="margin-top: 0">
            <span class="field-label">ACME 账号邮箱</span>
            <input v-model="acmeForm.email" class="input" type="email" placeholder="admin@example.com" autocomplete="off" spellcheck="false" />
            <span class="field-hint">用于接收 Let’s Encrypt 的到期提醒，申请证书前必填。</span>
          </label>
          <label class="field" style="margin-top: 0">
            <span class="field-label">ACME Directory URL</span>
            <input
              v-model="acmeForm.directoryUrl"
              class="input"
              type="text"
              placeholder="留空使用 Let’s Encrypt 生产环境"
              autocomplete="off"
              spellcheck="false"
            />
          </label>
        </div>
        <p class="field-hint" style="margin-top: -4px">
          测试时可填写 staging 地址：<code class="inline-code">https://acme-staging-v02.api.letsencrypt.org/directory</code>（签发的证书不受浏览器信任）。
        </p>

        <label class="check check-row" style="margin-top: 14px">
          <input v-model="acmeForm.autoRenew" type="checkbox" />
          <span>到期前 30 天自动续期（需要 Hub 持续运行且服务商凭据有效）</span>
        </label>

        <div v-if="acmeError" class="alert-error" role="alert">{{ acmeError }}</div>

        <div class="modal-actions" style="margin-top: 14px">
          <button class="btn" type="submit" :disabled="acmeBusy">
            {{ acmeBusy ? '保存中…' : '保存 ACME 设置' }}
          </button>
          <button
            class="btn btn-primary"
            type="button"
            :disabled="issueBusy || !savedProvider || !settings?.domain"
            :title="!settings?.domain ? '请先配置访问域名' : !savedProvider ? '请先在上方配置并保存 DNS 服务商账号' : ''"
            @click="confirmIssue"
          >
            <svg class="ic"><use href="#i-shield" /></svg>{{ issueBusy ? '正在申请，请稍候…' : '申请 / 续期证书' }}
          </button>
        </div>
        <div v-if="issueError" class="alert-error" role="alert" style="margin-top: 10px">{{ issueError }}</div>
        <p v-if="issueBusy" class="field-hint" style="margin-top: 8px">
          正在通过 DNS-01 验证并申请证书（通常 1–3 分钟），请保持页面打开；成功后当前连接会立即使用新证书。
        </p>
      </form>
    </div>
  </div>
</template>
