<template>
  <div>
    <h2>{{ everyone ? 'Audit' : 'My runs' }}</h2>
    <p class="muted">
      {{ everyone ? 'Who ran what, and which protected columns they could see.' : 'The queries you have run.' }}
    </p>

    <form class="filters" @submit.prevent="load()">
      <label v-if="everyone">User <input v-model="email" placeholder="part of email" /></label>
      <label>From <input v-model="from" type="date" /></label>
      <label>To <input v-model="to" type="date" /></label>
      <label class="check">
        <input v-model="onlyProtected" type="checkbox" /> May have shown protected data
      </label>
      <button type="submit" class="btn">Filter</button>
    </form>

    <div v-if="error" class="error" role="alert">{{ error }}</div>

    <table v-if="runs.length" class="table">
      <thead>
        <tr>
          <th>Time</th>
          <th v-if="everyone">User</th>
          <th>Query</th>
          <th>Connection</th>
          <th class="num">Rows</th>
          <th>Protected data</th>
          <th></th>
        </tr>
      </thead>
      <tbody>
        <template v-for="r in runs" :key="r.id">
          <tr>
            <td class="nowrap">{{ formatTime(r.started_at) }}</td>
            <td v-if="everyone">{{ r.user_email }}</td>
            <td>{{ r.query_id ? (r.query_name ?? 'Deleted query') : 'Ad-hoc SQL' }}</td>
            <td>{{ r.connection_name }}</td>
            <td class="num">{{ r.status === 'success' ? r.row_count : '–' }}</td>
            <td><span :class="['tag', disclosure(r).level]">{{ disclosure(r).text }}</span></td>
            <td>
              <button class="link" :aria-expanded="open === r.id" @click="open = open === r.id ? '' : r.id">
                {{ open === r.id ? 'Hide' : 'Details' }}
              </button>
            </td>
          </tr>
          <tr v-if="open === r.id">
            <td :colspan="everyone ? 7 : 6" class="details">
              <pre>{{ r.sql }}</pre>
              <dl>
                <template v-if="r.error_message"><dt>Error</dt><dd>{{ r.error_message }}</dd></template>
                <template v-if="r.parameters"><dt>Parameters</dt><dd>{{ JSON.stringify(r.parameters) }}</dd></template>
                <template v-if="r.masked_columns.length"><dt>Masked</dt><dd>{{ masked(r) }}</dd></template>
                <template v-if="r.row_mask"><dt>Row mask</dt><dd>{{ r.row_mask === 'applied' ? 'Applied' : 'Not applied, the user may see all rows' }}</dd></template>
                <dt>Role and groups</dt><dd>{{ r.user_role }} ({{ r.user_groups }})</dd>
                <template v-if="r.client_ip"><dt>IP address</dt><dd>{{ r.client_ip }}</dd></template>
                <template v-if="r.duration_ms !== null"><dt>Duration</dt><dd>{{ r.duration_ms }} ms</dd></template>
                <dt>Run id</dt><dd>{{ r.id }}</dd>
              </dl>
            </td>
          </tr>
        </template>
      </tbody>
    </table>
    <p v-else-if="!loading && !error" class="muted">No runs match.</p>

    <button v-if="more" class="btn" :disabled="loading" @click="load(true)">Show older</button>
  </div>
</template>

<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { listRuns, type RunLogEntry } from '../api/runs'

const props = defineProps<{ everyone: boolean }>()

const email = ref('')
const from = ref('')
const to = ref('')
const onlyProtected = ref(false)
const runs = ref<RunLogEntry[]>([])
const more = ref(false)
const open = ref('')
const loading = ref(false)
const error = ref('')

// Midnight in the user's time zone, moved a number of days.
function dayStart(date: string, addDays = 0): string | undefined {
  if (!date) return undefined
  const d = new Date(`${date}T00:00:00`)
  d.setDate(d.getDate() + addDays)
  return d.toISOString()
}

async function load(older = false) {
  loading.value = true
  error.value = ''
  try {
    const page = await listRuns(props.everyone, {
      email: email.value.trim() || undefined,
      from: dayStart(from.value),
      to: dayStart(to.value, 1), // include the whole last day
      protected: onlyProtected.value || undefined,
      before: older ? runs.value[runs.value.length - 1]?.id : undefined,
    })
    runs.value = older ? [...runs.value, ...page.runs] : page.runs
    more.value = page.more
  } catch (e: any) {
    if (!older) runs.value = []
    error.value = e.response?.data?.error ?? e.message
  } finally {
    loading.value = false
  }
}

function masked(r: RunLogEntry): string {
  return r.masked_columns.map(m => `${m.column} (${m.mask})`).join(', ')
}

function disclosure(r: RunLogEntry): { text: string; level: string } {
  if (r.status === 'running') return { text: 'Not finished', level: '' }
  if (r.status !== 'success') return { text: 'Failed, nothing shown', level: '' }
  if (!r.row_count) return { text: 'No rows', level: '' }
  if (!r.query_id) return { text: 'Unknown: ad-hoc is not masked', level: 'warn' }
  if (r.revealed_columns === null) return { text: 'Unknown: older run', level: 'warn' }
  const shown = [...r.revealed_columns]
  if (r.row_mask === 'bypassed') shown.push('restricted rows')
  if (shown.length) return { text: `Shown: ${shown.join(', ')}`, level: 'shown' }
  const hidden = r.masked_columns.map(m => m.column)
  if (r.row_mask === 'applied') hidden.push('restricted rows')
  if (hidden.length) return { text: `Masked: ${[...new Set(hidden)].join(', ')}`, level: 'masked' }
  return { text: 'None marked', level: '' }
}

function formatTime(s: string): string {
  return new Date(s).toLocaleString('sv-SE')
}

onMounted(() => load())
</script>

<style scoped>
h2 { margin: 0; }
.muted { color: #666; margin: 4px 0 16px; }
.filters { display: flex; flex-wrap: wrap; align-items: end; gap: 12px; margin-bottom: 16px; font-size: 13px; }
.filters label { display: flex; flex-direction: column; gap: 4px; color: #555; }
.filters .check { flex-direction: row; align-items: center; padding-bottom: 6px; }
.filters input:not([type='checkbox']) { border: 1px solid #bbb; border-radius: 4px; padding: 5px 8px; }
.btn { background: #fff; cursor: pointer; border: 1px solid #2563eb; color: #2563eb; border-radius: 4px; padding: 5px 14px; font-size: 13px; }
.btn:disabled { opacity: 0.5; }
.table { width: 100%; border-collapse: collapse; font-size: 14px; margin-bottom: 16px; }
.table th, .table td { text-align: left; padding: 8px 12px; border-bottom: 1px solid #eee; vertical-align: top; }
.table th { font-weight: 600; color: #555; }
.table .num { text-align: right; }
.nowrap { white-space: nowrap; }
.link { background: none; border: 0; padding: 0; color: #2563eb; font-size: 13px; cursor: pointer; }
.link:hover { text-decoration: underline; }
.tag { display: inline-block; border-radius: 4px; padding: 1px 8px; font-size: 13px; background: #f0f1f3; color: #444; }
.tag.shown { background: #fde8e8; color: #9b1c1c; }
.tag.warn { background: #fdf3d7; color: #7a4b00; }
.tag.masked { background: #e3f4e8; color: #19623a; }
.details { background: #fafafa; }
.details pre { margin: 0 0 12px; white-space: pre-wrap; font-size: 13px; }
.details dl { display: grid; grid-template-columns: max-content 1fr; gap: 4px 16px; margin: 0; font-size: 13px; }
.details dt { color: #666; }
.details dd { margin: 0; overflow-wrap: anywhere; }
.error { background: #fde8e8; color: #9b1c1c; border-radius: 4px; padding: 8px 12px; margin-bottom: 16px; }
</style>
