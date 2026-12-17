import { request, watchRows } from './api'

export function cancelRun(id: string) {
  return request('mutation Cancel($id:ID!){cancelAiRun(runId:$id){runId}}', {
    id,
  })
}

// Reconnect replays the run from its first event. Replace partial text at
// that boundary and deliver the validated terminal payload exactly once.
export function followRun(
  id: string,
  progress: (value: string) => void,
  finish: (result?: string, lost?: boolean) => void,
) {
  let partial = '',
    closed = false
  function done(result?: string, lost = false) {
    if (closed) return
    closed = true
    finish(result, lost)
  }
  const close = watchRows(
    `subscription GenerateEvents($id:ID!){
      rows:aiEvents(runId:$id,follow:true){kind body}}`,
    { id },
    (rows) => {
      if (closed) return
      for (const row of rows) {
        if (row.kind === 'run') partial = ''
        if (row.kind === 'action') partial += row.body
        if (row.kind === 'result') return done(row.body)
        if (row.kind === 'cancelled' || row.kind === 'failed') return done()
      }
      progress(partial)
    },
    () => done(undefined, true),
  )
  return () => {
    closed = true
    close()
  }
}
