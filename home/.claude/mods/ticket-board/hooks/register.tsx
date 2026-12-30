import { atom, read, update } from 'claude-code'
import type { EngineInterface, Register } from 'claude-code'

import type { Run } from '../types'
import { assignmentOf, boardOf, compactRefs, elapsed, isNewSpec, summaryOf, ticketsOf } from './board'

const PANE = 'tickets'
const TITLE = 'Tickets'
const TICK_MS = 30_000

const tickets = atom({ plugin: 'ticket-board', key: 'tickets' } as const, [], { shape: 'tickets-1' })
const runs = atom({ plugin: 'ticket-board', key: 'runs' } as const, [], { shape: 'runs-1' })
const now = atom({ plugin: 'ticket-board', key: 'now' } as const, 0)

const isPaneVisible = async ($: EngineInterface): Promise<boolean> =>
  (await $.ui.panes()).some(pane => pane.id === PANE && pane.isPlaced && pane.isShown)

/** The status line stands in for the pane while the pane is out of sight. */
const syncStatus = async ($: EngineInterface): Promise<void> => {
  const board = boardOf(await read($, tickets), await read($, runs))
  $.ui.status((await isPaneVisible($)) ? undefined : summaryOf(board))
}

let latestRefresh = 0

const refreshTickets = async ($: EngineInterface): Promise<void> => {
  // Task calls run in parallel, so an older listing can arrive last; only the newest may land.
  const refresh = ++latestRefresh
  const listed = await $.tool.call({ tool: 'TaskList' })
  if (listed.deny !== undefined || listed.isError) {
    $.ui.log(`the board was not updated because TaskList failed: ${listed.deny ?? listed.text}`)
    return
  }
  if (refresh !== latestRefresh) return

  const before = await read($, tickets)
  const after = ticketsOf(listed.result.tasks)
  if (isNewSpec(before, after)) await update($, runs, () => [])
  await update($, tickets, () => after)
  if (before.length === 0 && after.length > 0) await $.ui.open({ id: PANE, title: TITLE })
  await syncStatus($)
}

const recordRun = async ($: EngineInterface, run: Run): Promise<void> => {
  await update($, now, () => run.startedAt)
  await update($, runs, list => [...list.filter(one => one.agentId !== run.agentId), run])
  await syncStatus($)
}

export const register: Register = on => {
  on('session.start', async ($, e, next) => {
    const started = await next(e)
    await $.command.register({ name: 'board', description: 'Show or hide the ticket board' })
    $.clock.every(TICK_MS, async () => {
      if (!(await read($, runs)).some(run => run.status === 'running')) return
      const time = await $.clock.now()
      await update($, now, () => time)
    })
    // A resumed session keeps its tasks; a session without the task tools has none to show.
    if ((await $.tool.list()).some(tool => tool.name === 'TaskList')) await refreshTickets($)
    return started
  })

  on('command.run', { command: 'board' }, async $ => {
    if (await isPaneVisible($)) {
      await $.ui.close({ id: PANE })
      await syncStatus($)
      return { text: 'Ticket board hidden.' }
    }
    const opened = await $.ui.open({ id: PANE, title: TITLE })
    await syncStatus($)
    return { text: opened.isPlaced ? 'Ticket board shown.' : `The ticket board could not be drawn: ${opened.reason}.` }
  })

  on('ui.close', { id: PANE }, async ($, e, next) => {
    const closed = await next(e)
    await syncStatus($)
    return closed
  })

  on('tool.call', { tool: ['TaskCreate', 'TaskUpdate'] }, async ($, e, next) => {
    const ran = await next(e)
    await refreshTickets($)
    return ran
  })

  on('agent.spawn', async ($, e, next) => {
    const spawned = await next(e)
    const { agentId } = spawned
    if (agentId === undefined) return spawned
    const known = (await read($, runs)).find(run => run.agentId === agentId)
    const assignment = known ?? assignmentOf(e.description)
    if (assignment === undefined) return spawned
    const { key, role } = assignment
    await recordRun($, { agentId, key, role, status: 'running', startedAt: await $.clock.now() })
    return spawned
  })

  on('agent.report', async ($, e, next) => {
    const report = await next(e)
    if (!(await read($, runs)).some(run => run.agentId === e.agentId)) return report
    await update($, runs, list =>
      list.map(run => (run.agentId === e.agentId ? { ...run, status: e.status } : run)),
    )
    await syncStatus($)
    return report
  })

  on('ui.render', { component: 'Pane', requestId: PANE }, async ($, e) => {
    const { Box, Text } = $.ui.resolve(e)
    const board = boardOf(await read($, tickets), await read($, runs))
    const time = await read($, now)

    if (board.total === 0) return <Text dimColor>No tickets yet. /implement-spec fills this board.</Text>

    const refWidth = Math.max(...(await read($, tickets)).map(ticket => ticket.ref.length)) + 1
    const row = (ref: string, title: string, detail: string, color?: string) => (
      <Box gap={1}>
        <Box width={refWidth} flexShrink={0}>
          <Text dimColor>{ref}</Text>
        </Box>
        <Box flexGrow={1} flexShrink={1} minWidth={0}>
          <Text wrap="truncate-end">{title}</Text>
        </Box>
        <Box flexShrink={0}>
          <Text color={color} dimColor={color === undefined}>
            {detail}
          </Text>
        </Box>
      </Box>
    )
    const section = (heading: string, rows: JSX.Element[]) =>
      rows.length > 0 && (
        <Box flexDirection="column" marginTop={1}>
          <Text bold>{heading}</Text>
          {rows}
        </Box>
      )
    const line = (heading: string, refs: string) =>
      refs !== '' && (
        <Box marginTop={1} gap={1}>
          <Text bold>{heading}</Text>
          <Text dimColor>{refs}</Text>
        </Box>
      )

    return (
      <Box flexDirection="column">
        <Text>
          {board.done.length}/{board.total} done
        </Text>
        {section('FAILED', board.failed.map(({ ticket, label }) => row(ticket.ref, ticket.title, label, 'error')))}
        {section(
          'ACTIVE',
          board.active.map(({ ticket, label, startedAt }) =>
            row(
              ticket.ref,
              ticket.title,
              startedAt === undefined ? label : `${label} ${elapsed(Math.max(0, time - startedAt))}`,
              'success',
            ),
          ),
        )}
        {section('READY', board.ready.map(ticket => row(ticket.ref, ticket.title, 'no agent yet', 'warning')))}
        {section(
          'NEXT',
          board.next.map(({ ticket, after }) => row(ticket.ref, ticket.title, `after ${after.join(', ')}`)),
        )}
        {line('LATER', compactRefs(board.later))}
        {line('DONE', compactRefs(board.done))}
      </Box>
    )
  })
}
