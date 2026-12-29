import { api } from './client'
import type { Column } from './queries'

export type RunResult = {
  run_id: string
  columns: { name: string; type: string }[]
  rows: any[][]
  truncated: boolean
  row_count: number
  masked_columns?: { column: string; mask: string }[]
}
export type CreateRunInput = {
  connection_id: string
  query_id?: string
  sql: string
  parameters?: Record<string, any>
}

export async function createRun(input: CreateRunInput): Promise<RunResult> {
  const { data } = await api.post('/runs', input)
  return data
}

export function downloadCSV(result: RunResult, filename = 'export.csv') {
  const header = result.columns.map(c => c.name).join(',')
  const rows = result.rows.map(row =>
    row.map(val => {
      if (val === null || val === undefined) return ''
      const str = String(val)
      return str.includes(',') || str.includes('"') || str.includes('\n')
        ? `"${str.replace(/"/g, '""')}"`
        : str
    }).join(',')
  )
  const csv = [header, ...rows].join('\n')
  const blob = new Blob(['\ufeff' + csv], { type: 'text/csv;charset=utf-8;' })
  triggerDownload(blob, filename)
}

export function downloadExcel(result: RunResult, filename = 'export.xlsx') {
  // Enkel TSV som Excel öppnar direkt
  const header = result.columns.map(c => c.name).join('\t')
  const rows = result.rows.map(row =>
    row.map(val => val === null || val === undefined ? '' : String(val)).join('\t')
  )
  const tsv = [header, ...rows].join('\n')
  const blob = new Blob([tsv], { type: 'application/vnd.ms-excel;charset=utf-8;' })
  triggerDownload(blob, filename)
}

function triggerDownload(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  a.click()
  URL.revokeObjectURL(url)
}

export type RunLogEntry = {
  id: string
  user_email: string
  user_role: string
  user_groups: string
  connection_name: string
  query_id: string | null
  query_name: string | null
  sql: string
  parameters: Record<string, any> | null
  masked_columns: { column: string; mask: string }[]
  revealed_columns: string[] | null // null when the run is older than this field
  row_mask: 'applied' | 'bypassed' | null
  started_at: string
  duration_ms: number | null
  row_count: number | null
  status: string
  error_message: string | null
  client_ip: string | null
}

export type RunFilter = {
  email?: string
  from?: string
  to?: string
  protected?: boolean
  before?: string
}

export async function listRuns(everyone: boolean, filter: RunFilter): Promise<{ runs: RunLogEntry[]; more: boolean }> {
  const { data } = await api.get(everyone ? '/audit/runs' : '/runs', { params: filter })
  return data
}
