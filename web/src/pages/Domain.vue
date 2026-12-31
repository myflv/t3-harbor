<script setup>
import { state } from '../store.js'
</script>

<template>
  <section class="page" :class="{ active: state.page === 'domain' }" id="page-domain">
    <div class="page-head">
      <div class="page-head-text">
        <h1>域名与 HTTPS</h1>
        <p>Hub 在非标准端口上终结 TLS，按子域名把请求分发给各个环境。</p>
      </div>
    </div>

    <div class="grid two">
      <section class="card">
        <div class="card-head">
          <div class="card-title"><h2>访问地址</h2><p>泛域名解析到同一台 Hub</p></div>
          <span class="badge accent">单端口</span>
        </div>
        <ul class="kv">
          <li><span>控制台</span><code>https://connect.t3.example.com:18443</code></li>
          <li><span>环境</span><code>https://&lt;环境&gt;.t3.example.com:18443</code></li>
          <li><span>示例</span><code>https://box1.t3.example.com:18443</code></li>
        </ul>
        <div class="note-inline">
          <svg class="ic"><use href="#i-globe" /></svg>泛域名只需一条 <code>*.t3.example.com</code> 的 A/AAAA 记录。
        </div>
      </section>

      <section class="card">
        <div class="card-head">
          <div class="card-title"><h2>证书</h2><p>ACME DNS-01 自动签发与续期</p></div>
          <span class="badge ok"><i class="dot ok"></i>有效</span>
        </div>
        <div class="cert-block">
          <div class="cert-domain"><code>*.t3.example.com</code></div>
          <div class="cert-meta"><span>有效期至 2026 年 3 月 9 日</span><strong>剩 68 天</strong></div>
          <div class="hub-progress"><span style="width: 68%"></span></div>
        </div>
        <ul class="kv">
          <li><span>DNS 服务商</span><span class="kv-strong">腾讯云 DNSPod</span></li>
          <li><span>自动续期</span><span class="kv-strong">到期前 30 天</span></li>
          <li><span>最近续期</span><span class="kv-strong">2025 年 12 月 9 日 03:12</span></li>
        </ul>
      </section>
    </div>
  </section>
</template>
