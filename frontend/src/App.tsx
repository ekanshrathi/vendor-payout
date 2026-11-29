import { useState } from 'react'

type Status = 'DRAFT' | 'APPROVED' | 'SENT'
type Payout = {
  id: string
  vendor_code: string
  week: string
  shipment_count: number
  gross: number
  tds: number
  net: number
  status: Status
}
type UploadResult = {
  total_rows: number
  inserted: number
  duplicates: number
  errors: { row: number; reason: string }[]
}

async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch('/api' + path, init)
  const body = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error(body.error ?? `Request failed (${res.status})`)
  return body as T
}

const badge: Record<Status, string> = {
  DRAFT: 'bg-gray-200 text-gray-800',
  APPROVED: 'bg-yellow-200 text-yellow-900',
  SENT: 'bg-green-200 text-green-900',
}

export default function App() {
  const [week, setWeek] = useState('2026-W47')
  const [upload, setUpload] = useState<UploadResult | null>(null)
  const [payouts, setPayouts] = useState<Payout[]>([])
  const [page, setPage] = useState(1)
  const [total, setTotal] = useState(0)
  const [error, setError] = useState('')
  const pageSize = 10

  const run = async (fn: () => Promise<void>) => {
    setError('')
    try {
      await fn()
    } catch (e) {
      setError((e as Error).message)
    }
  }

  const load = (p = page) =>
    run(async () => {
      const r = await api<{ data: Payout[]; total: number }>(
        `/payouts?week=${week}&page=${p}&page_size=${pageSize}`
      )
      setPayouts(r.data)
      setTotal(r.total)
      setPage(p)
    })

  const onUpload = (file: File) =>
    run(async () => {
      const fd = new FormData()
      fd.append('file', file)
      setUpload(await api<UploadResult>('/shipments/upload', { method: 'POST', body: fd }))
    })

  const calculate = () =>
    run(async () => {
      await api(`/payouts/calculate?week=${week}`, { method: 'POST' })
      await load(1)
    })

  const act = (id: string, action: 'approve' | 'send') =>
    run(async () => {
      const headers: Record<string, string> = {}
      if (action === 'send') headers['Idempotency-Key'] = crypto.randomUUID()
      await api(`/payouts/${id}/${action}`, { method: 'POST', headers })
      await load()
    })

  return (
    <div className="mx-auto max-w-5xl space-y-6 p-6">
      <h1 className="text-2xl font-bold">Vendor Payouts</h1>

      {error && <div className="rounded bg-red-100 p-3 text-red-800">{error}</div>}

      <section className="rounded border p-4">
        <h2 className="mb-2 font-semibold">1. Upload shipments (CSV)</h2>
        <input
          type="file"
          accept=".csv"
          onChange={(e) => e.target.files?.[0] && onUpload(e.target.files[0])}
        />
        {upload && (
          <div className="mt-3 text-sm">
            <p>
              Total rows: {upload.total_rows} | Inserted: {upload.inserted} | Duplicates:{' '}
              {upload.duplicates}
            </p>
            {upload.errors.length > 0 && (
              <ul className="mt-1 list-disc pl-5 text-red-700">
                {upload.errors.map((e) => (
                  <li key={e.row}>
                    Row {e.row}: {e.reason}
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}
      </section>

      <section className="rounded border p-4">
        <h2 className="mb-2 font-semibold">2. Calculate weekly payout</h2>
        <input
          className="mr-2 rounded border px-2 py-1"
          value={week}
          onChange={(e) => setWeek(e.target.value)}
          placeholder="2026-W47"
        />
        <button className="mr-2 rounded bg-blue-600 px-3 py-1 text-white" onClick={calculate}>
          Calculate
        </button>
        <button className="rounded border px-3 py-1" onClick={() => load(1)}>
          Load
        </button>
      </section>

      <section className="rounded border p-4">
        <h2 className="mb-2 font-semibold">3. Payouts</h2>
        <table className="w-full text-left text-sm">
          <thead>
            <tr className="border-b">
              <th className="px-3 py-1">Vendor</th>
              <th className="px-3 py-1">Shipments</th>
              <th className="px-3 py-1">Gross</th>
              <th className="px-3 py-1">TDS</th>
              <th className="px-3 py-1">Net</th>
              <th className="px-3 py-1">Status</th>
              <th className="px-3 py-1"></th>
            </tr>
          </thead>
          <tbody>
            {payouts.map((p) => (
              <tr key={p.id} className="border-b">
                <td className="px-3">{p.vendor_code}</td>
                <td className="px-3">{p.shipment_count}</td>
                <td className="px-3">₹{p.gross.toFixed(2)}</td>
                <td className="px-3">₹{p.tds.toFixed(2)}</td>
                <td className="px-3">₹{p.net.toFixed(2)}</td>
                <td>
                  <span className={`rounded px-2 py-0.5 ${badge[p.status]}`}>{p.status}</span>
                </td>
                <td className="space-x-2 py-1">
                  <button
                    disabled={p.status !== 'DRAFT'}
                    onClick={() => act(p.id, 'approve')}
                    className="rounded bg-yellow-500 px-2 py-0.5 text-white disabled:opacity-30"
                  >
                    Approve
                  </button>
                  <button
                    disabled={p.status !== 'APPROVED'}
                    onClick={() => act(p.id, 'send')}
                    className="rounded bg-green-600 px-2 py-0.5 text-white disabled:opacity-30"
                  >
                    Send
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        <div className="mt-3 flex items-center gap-3 text-sm">
          <button
            disabled={page <= 1}
            onClick={() => load(page - 1)}
            className="rounded border px-2 disabled:opacity-30"
          >
            Prev
          </button>
          <span>
            Page {page} of {Math.max(1, Math.ceil(total / pageSize))}
          </span>
          <button
            disabled={page * pageSize >= total}
            onClick={() => load(page + 1)}
            className="rounded border px-2 disabled:opacity-30"
          >
            Next
          </button>
        </div>
      </section>
    </div>
  )
}