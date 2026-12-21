// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SwarmV2ArtifactPreview from './SwarmV2ArtifactPreview'
import type { SwarmV2Artifact, SwarmV2Member } from './swarm-v2-api'

const mocks = vi.hoisted(() => ({
  api: vi.fn(),
  messageError: vi.fn(),
}))

vi.mock('../../api', () => ({
  api: mocks.api,
  openEventStream: vi.fn(),
}))

vi.mock('../../i18n', () => ({
  useI18n: () => ({
    locale: 'zh-CN',
    t: (key: string, vars?: Record<string, string | number>) => {
      if (!vars) return key
      return Object.entries(vars).reduce((acc, [k, v]) => `${acc} ${k}=${v}`, key)
    },
  }),
}))

vi.mock('antd', async () => {
  const actual = await vi.importActual<typeof import('antd')>('antd')
  return {
    ...actual,
    message: {
      ...actual.message,
      error: mocks.messageError,
    },
  }
})

vi.mock('../files/fileview/FileView', () => ({
  FileView: ({ path }: { path: string }) => <div data-testid="file-view">{path}</div>,
}))

vi.mock('../Timestamp', () => ({
  default: ({ value }: { value: number }) => <span data-testid="ts">{value}</span>,
}))

const members: SwarmV2Member[] = [
  {
    id: 'mem-1',
    slug: 'data',
    name: 'Data',
    role: 'member',
    mission: 'Analyze',
    missionVersion: 1,
    executor: 'codex',
    model: 'gpt-5.4',
    sessionId: 'sw-1',
    paused: false,
    retired: false,
    lastError: '',
    state: 'idle',
    createdMs: 1000,
    updatedMs: 1000,
  },
]

const memberById = new Map(members.map(m => [m.id, m]))
const now = Date.now()

const sampleArtifacts: SwarmV2Artifact[] = [
  {
    id: 'art-deliv',
    taskId: 'tsk-1',
    memberId: 'mem-1',
    memberName: 'Data',
    path: '.roami/teams/promo/deliverables/2026-12-21/report.html',
    summary: 'Final report',
    sha256: 'aaa',
    bytes: 2048,
    createdMs: now - 1000,
    kind: 'deliverable',
    revision: 3,
    archived: false,
    updatedMs: now,
    updatedByMemberId: 'mem-2',
    updatedByMemberName: 'Main',
  },
  {
    id: 'art-evid',
    taskId: 'tsk-1',
    memberId: 'mem-1',
    memberName: 'Data',
    path: '.roami/teams/promo/deliverables/2026-12-21/raw-log.txt',
    summary: 'Raw capture',
    sha256: 'bbb',
    bytes: 512,
    createdMs: now - 2000,
    kind: 'evidence',
    revision: 1,
    archived: false,
  },
]

describe('SwarmV2ArtifactPreview', () => {
  beforeEach(() => {
    mocks.api.mockReset()
    mocks.messageError.mockReset()
  })

  afterEach(() => {
    cleanup()
  })

  it('defaults to deliverables, switches to all and archived, and displays revision and reviser', async () => {
    mocks.api.mockImplementation(async (method: string, path: string) => {
      if (method === 'GET' && path.includes('/artifacts') && path.includes('archived=archived')) {
        return {
          data: [
            {
              id: 'art-arch',
              taskId: 'tsk-0',
              memberId: 'mem-1',
              memberName: 'Data',
              path: 'materials/old-draft.md',
              summary: 'Archived draft',
              sha256: 'ccc',
              bytes: 128,
              createdMs: now - 3000,
              kind: 'deliverable',
              revision: 1,
              archived: true,
            },
          ],
        }
      }
      return { data: [] }
    })

    render(
      <SwarmV2ArtifactPreview
        swarmId="sw-promo"
        artifacts={sampleArtifacts}
        selectedArtifactId={null}
        onSelectArtifact={vi.fn()}
        acceptanceById={new Map()}
        memberById={memberById}
        projectDir="/repo/promo"
        onRequestChanges={vi.fn()}
      />,
    )

    // Default filter: deliverable only (evidence hidden)
    expect(screen.getByText('report.html')).toBeTruthy()
    expect(screen.queryByText('raw-log.txt')).toBeNull()
    expect(screen.getByText('swarm.v2.artifact.revision revision=3')).toBeTruthy()
    expect(screen.getByText('swarm.v2.artifact.revisedBy name=Main')).toBeTruthy()

    // Switch to 'all': shows both deliverable and evidence
    fireEvent.click(screen.getByRole('tab', { name: 'swarm.v2.artifact.filterAllActive' }))
    expect(screen.getByText('report.html')).toBeTruthy()
    expect(screen.getByText('raw-log.txt')).toBeTruthy()

    // Switch to 'archived': fetches archived=archived on demand
    fireEvent.click(screen.getByRole('tab', { name: 'swarm.v2.artifact.filterArchived' }))
    await waitFor(() => {
      expect(screen.getByText('old-draft.md')).toBeTruthy()
    })
    expect(screen.queryByText('report.html')).toBeNull()
  })

  it('archives an artifact via PATCH and reports errors via message.error', async () => {
    const onChanged = vi.fn()
    mocks.api.mockResolvedValueOnce({
      data: { ...sampleArtifacts[0], archived: true },
    })

    render(
      <SwarmV2ArtifactPreview
        swarmId="sw-promo"
        artifacts={[sampleArtifacts[0]]}
        selectedArtifactId={null}
        onSelectArtifact={vi.fn()}
        acceptanceById={new Map()}
        memberById={memberById}
        projectDir="/repo/promo"
        onRequestChanges={vi.fn()}
        onArtifactsChanged={onChanged}
      />,
    )

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.artifact.archive' }))
    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith(
        'PATCH',
        '/v2/swarms/sw-promo/artifacts/art-deliv',
        { archived: true },
      )
      expect(onChanged).toHaveBeenCalledTimes(1)
    })

    // Failure path surfaces message.error
    mocks.api.mockRejectedValueOnce(new Error('SERVER_ERR'))
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.artifact.archive' }))
    await waitFor(() => {
      expect(mocks.messageError).toHaveBeenCalledWith('swarm.v2.artifact.archiveFailed reason=SERVER_ERR')
    })
  })

  it('unarchives an archived artifact via PATCH archived=false and removes it from archived view', async () => {
    const onChanged = vi.fn()
    const archivedItem: SwarmV2Artifact = {
      id: 'art-arch-1',
      taskId: 'tsk-9',
      memberId: 'mem-1',
      memberName: 'Data',
      path: 'materials/old-brief.md',
      summary: 'Old brief',
      sha256: 'ddd',
      bytes: 256,
      createdMs: now - 5000,
      kind: 'deliverable',
      revision: 1,
      archived: true,
    }
    let unarchived = false
    mocks.api.mockImplementation(async (method: string, path: string, body?: unknown) => {
      if (method === 'GET' && path.includes('/artifacts') && path.includes('archived=archived')) {
        return { data: unarchived ? [] : [archivedItem] }
      }
      if (method === 'PATCH' && path === '/v2/swarms/sw-promo/artifacts/art-arch-1') {
        expect(body).toEqual({ archived: false })
        unarchived = true
        return { data: { ...archivedItem, archived: false } }
      }
      return { data: [] }
    })

    render(
      <SwarmV2ArtifactPreview
        swarmId="sw-promo"
        artifacts={[]}
        selectedArtifactId={null}
        onSelectArtifact={vi.fn()}
        acceptanceById={new Map()}
        memberById={memberById}
        projectDir="/repo/promo"
        onRequestChanges={vi.fn()}
        onArtifactsChanged={onChanged}
      />,
    )

    fireEvent.click(screen.getByRole('tab', { name: 'swarm.v2.artifact.filterArchived' }))
    expect(await screen.findByText('old-brief.md')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.artifact.unarchive' }))
    await waitFor(() => {
      expect(onChanged).toHaveBeenCalledTimes(1)
      expect(screen.queryByText('old-brief.md')).toBeNull()
    })
  })
})
