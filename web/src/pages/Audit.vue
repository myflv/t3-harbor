<script setup>
import { state } from '../store.js'
</script>

<template>
  <section class="page" :class="{ active: state.page === 'audit' }" id="page-audit">
    <div class="page-head">
      <div class="page-head-text">
        <h1>审计日志</h1>
        <p>登录、配对、用户管理与证书变更都会记录在这里。</p>
      </div>
      <div class="page-head-actions">
        <button class="btn" type="button">导出</button>
      </div>
    </div>

    <section class="card">
      <div class="table-wrap">
        <table class="data">
          <thead>
            <tr><th>时间</th><th>操作者</th><th>事件</th><th>来源</th><th class="right">结果</th></tr>
          </thead>
          <tbody>
            <tr v-for="(row, i) in state.audit" :key="i">
              <td class="dim">{{ row.time }}</td>
              <td>{{ row.actor }}</td>
              <td>{{ row.event }}</td>
              <td><code class="addr">{{ row.ip }}</code></td>
              <td class="right">
                <span v-if="row.result === 'ok'" class="badge ok">成功</span>
                <span v-else class="badge warn">重试</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <div class="table-foot">
        <span>共 {{ state.audit.length }} 条记录</span>
        <span>保留 90 天</span>
      </div>
    </section>
  </section>
</template>
