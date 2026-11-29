import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  GitBranch,
  GitFork,
  GitMerge,
  RefreshCw,
  Archive,
  ArchiveRestore,
  ArrowDown,
  ArrowUp,
  Plus,
  Check,
  Copy,
  AlertTriangle,
  History,
  MoreHorizontal,
  Pencil,
  Search,
  Trash2,
  Eye,
  X,
} from 'lucide-react'
import {
  api,
  type AgentDetail,
  type AgentBranch,
  type AgentVersionSummary,
  type MergePreview,
  type RebasePreview,
} from '../api'
import Button from './Button'
import Modal from './Modal'
import {
  VersionCompareModal,
  VersionGraph,
  VersionHistoryDrawer,
  shortDate,
  useVersionHistory,
  type HistoryEntry,
} from './VersionHistory'

interface AgentVersioningPanelProps {
  agent: AgentDetail
  versions: AgentVersionSummary[]
  activeBranchId: string
  viewingVersionId: string | null
  publishing: boolean
  onSelectBranch: (branchId: string) => void
  onSelectVersion: (versionId: string | null) => void
  onPublishToBranch: (branchId: string, commitMessage: string) => Promise<void>
  onRefresh: () => Promise<void>
  /** Pedido vindo de fora do painel (seletor de branch, menu Publicar): abrir um diálogo. */
  intent?: { kind: 'create' | 'traffic'; n: number }
}

export default function AgentVersioningPanel({
  agent,
  versions,
  activeBranchId,
  viewingVersionId,
  publishing,
  onSelectBranch,
  onSelectVersion,
  onPublishToBranch,
  onRefresh,
  intent,
}: AgentVersioningPanelProps) {
  const [search, setSearch] = useState('')
  const [statusFilter, setStatusFilter] = useState<'active' | 'archived' | 'all'>('active')
  const [menu, setMenu] = useState<{ id: string; top: number; right: number } | null>(null)
  const [historyBranch, setHistoryBranch] = useState<AgentBranch | null>(null)
  const [graphOpen, setGraphOpen] = useState(false)
  const [compareEntry, setCompareEntry] = useState<HistoryEntry | null>(null)
  const [trafficOpen, setTrafficOpen] = useState(false)
  const [textEdit, setTextEdit] = useState<{ branch: AgentBranch; field: 'name' | 'description'; value: string } | null>(null)
  const [savingText, setSavingText] = useState(false)
  const history = useVersionHistory(agent.id, `${versions.length}:${versions[0]?.id || ''}`)
  const [enabling, setEnabling] = useState(false)
  const [errorMsg, setErrorMsg] = useState('')
  const [feedbackMsg, setFeedbackMsg] = useState('')
  const [, setCopiedId] = useState<string | null>(null)

  // Modal Nova Branch
  const [createBranchOpen, setCreateBranchOpen] = useState(false)
  const [newBranchName, setNewBranchName] = useState('')
  const [newBranchDesc, setNewBranchDesc] = useState('')
  const [newBranchParentVer, setNewBranchParentVer] = useState('')
  const [creatingBranch, setCreatingBranch] = useState(false)

  // Modal Publicar Versão (Commit)
  const [commitModalOpen, setCommitModalOpen] = useState(false)
  const [commitMessage, setCommitMessage] = useState('')

  // Modal Merge + Preview
  const [mergeModalBranch, setMergeModalBranch] = useState<AgentBranch | null>(null)
  const [mergeTargetBranchId, setMergeTargetBranchId] = useState('Main')
  const [mergeArchiveSource, setMergeArchiveSource] = useState(true)
  const [mergeForce, setMergeForce] = useState(false)
  const [mergePreview, setMergePreview] = useState<MergePreview | null>(null)
  const [mergePreviewError, setMergePreviewError] = useState('')
  const [loadingMergePreview, setLoadingMergePreview] = useState(false)
  const [merging, setMerging] = useState(false)

  // Modal Rebase + Preview
  const [rebaseModalBranch, setRebaseModalBranch] = useState<AgentBranch | null>(null)
  const [rebasePreview, setRebasePreview] = useState<RebasePreview | null>(null)
  const [rebasePreviewError, setRebasePreviewError] = useState('')
  const [loadingRebasePreview, setLoadingRebasePreview] = useState(false)
  const [rebasing, setRebasing] = useState(false)

  // Estado de Traffic Deployment
  const branches = agent.branches || []
  const activeBranches = branches.filter((b) => !b.archived)
  const [trafficDraft, setTrafficDraft] = useState<Record<string, number>>(() => {
    const map: Record<string, number> = {}
    for (const b of branches) {
      if (!b.archived) map[b.id] = b.traffic_percentage
    }
    return map
  })
  const [savingTraffic, setSavingTraffic] = useState(false)

  const syncTrafficFromBranches = (list: AgentBranch[]) => {
    const next: Record<string, number> = {}
    for (const b of list) {
      if (!b.archived) next[b.id] = b.traffic_percentage
    }
    setTrafficDraft(next)
  }

  useEffect(() => {
    if (!intent || !agent.versioning_enabled) return
    if (intent.kind === 'create') openCreateBranchModal()
    else {
      syncTrafficFromBranches(agent.branches || [])
      setTrafficOpen(true)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [intent?.n])

  const copyCode = (code: string) => {
    navigator.clipboard.writeText(code)
    setCopiedId(code)
    setTimeout(() => setCopiedId((prev) => (prev === code ? null : prev)), 1500)
  }

  const handleEnableVersioning = async () => {
    setErrorMsg('')
    setEnabling(true)
    try {
      await api(`/api/agents/${agent.id}/versioning/enable`, { method: 'POST' })
      setFeedbackMsg('Controle de versão habilitado permanentemente com a branch Main (100% tráfego).')
      await onRefresh()
    } catch (e: any) {
      setErrorMsg(e.message || 'Falha ao habilitar controle de versão')
    } finally {
      setEnabling(false)
    }
  }

  const openCreateBranchModal = (parentVersionCode?: string) => {
    setErrorMsg('')
    setNewBranchName('')
    setNewBranchDesc('')
    setNewBranchParentVer(
      parentVersionCode ||
        agent.current_branch?.head_version_id ||
        versions[0]?.version_id ||
        '',
    )
    setCreateBranchOpen(true)
  }

  const handleCreateBranch = async () => {
    if (!newBranchName.trim()) return
    setCreatingBranch(true)
    setErrorMsg('')
    try {
      const res = await api<{ created_branch_id: string; created_version_id: string }>(
        `/api/agents/${agent.id}/branches`,
        {
          method: 'POST',
          body: JSON.stringify({
            name: newBranchName.trim(),
            description: newBranchDesc.trim(),
            parent_version_id: newBranchParentVer,
          }),
        },
      )
      setCreateBranchOpen(false)
      setFeedbackMsg(
        `Branch "${newBranchName.trim()}" (${res.created_branch_id}) criada na versão inicial ${res.created_version_id}.`,
      )
      await onRefresh()
      onSelectBranch(res.created_branch_id)
    } catch (e: any) {
      setErrorMsg(e.message || 'Erro ao criar branch')
    } finally {
      setCreatingBranch(false)
    }
  }

  const handleArchiveToggle = async (b: AgentBranch) => {
    setErrorMsg('')
    try {
      await api(`/api/agents/${agent.id}/branches/${encodeURIComponent(b.id)}`, {
        method: 'PATCH',
        body: JSON.stringify({ archived: !b.archived }),
      })
      setFeedbackMsg(
        !b.archived
          ? `Branch "${b.name}" arquivada com sucesso.`
          : `Branch "${b.name}" restaurada com sucesso.`,
      )
      await onRefresh()
    } catch (e: any) {
      setErrorMsg(e.message || 'Não foi possível alterar o arquivamento da branch')
    }
  }

  const handleDiscardDraft = async (b: AgentBranch) => {
    setErrorMsg('')
    try {
      await api(`/api/agents/${agent.id}/branches/${encodeURIComponent(b.id)}/draft`, {
        method: 'DELETE',
      })
      setFeedbackMsg(`Rascunho (Draft) descartado na branch "${b.name}".`)
      await onRefresh()
    } catch (e: any) {
      setErrorMsg(e.message || 'Erro ao descartar rascunho')
    }
  }

  const openMergeModal = async (sourceBranch: AgentBranch) => {
    const mainB = branches.find((b) => b.is_main)
    const defaultTarget =
      sourceBranch.is_main
        ? activeBranches.find((b) => b.id !== sourceBranch.id)?.id || 'Main'
        : mainB?.id || 'Main'
    setMergeModalBranch(sourceBranch)
    setMergeTargetBranchId(defaultTarget)
    setMergeArchiveSource(!sourceBranch.is_main)
    setMergeForce(false)
    await loadMergePreview(sourceBranch.id, defaultTarget, false)
  }

  const loadMergePreview = async (srcId: string, tgtId: string, force: boolean) => {
    setLoadingMergePreview(true)
    setMergePreviewError('')
    setMergePreview(null)
    try {
      const p = await api<MergePreview>(
        `/api/agents/${agent.id}/branches/${encodeURIComponent(srcId)}/preview-merge`,
        {
          method: 'POST',
          body: JSON.stringify({ target_branch_id: tgtId, force }),
        },
      )
      setMergePreview(p)
    } catch (e: any) {
      setMergePreviewError(e.message || 'Não há alterações para mesclar')
    } finally {
      setLoadingMergePreview(false)
    }
  }

  const handleConfirmMerge = async () => {
    if (!mergeModalBranch) return
    setMerging(true)
    setErrorMsg('')
    try {
      await api(
        `/api/agents/${agent.id}/branches/${encodeURIComponent(mergeModalBranch.id)}/merge`,
        {
          method: 'POST',
          body: JSON.stringify({
            target_branch_id: mergeTargetBranchId,
            archive_source_branch: mergeArchiveSource,
            force: mergeForce,
          }),
        },
      )
      const targetObj = branches.find((b) => b.id === mergeTargetBranchId || b.name === mergeTargetBranchId)
      setMergeModalBranch(null)
      setFeedbackMsg(
        `Merge concluído! Nova versão criada em "${targetObj?.name || mergeTargetBranchId}" e tráfego transferido automaticamente.`,
      )
      await onRefresh()
      if (targetObj) {
        onSelectBranch(targetObj.id)
      }
    } catch (e: any) {
      setMergePreviewError(e.message || 'Falha ao executar merge')
    } finally {
      setMerging(false)
    }
  }

  const openRebaseModal = async (branch: AgentBranch) => {
    setRebaseModalBranch(branch)
    setLoadingRebasePreview(true)
    setRebasePreviewError('')
    setRebasePreview(null)
    try {
      const p = await api<RebasePreview>(
        `/api/agents/${agent.id}/branches/${encodeURIComponent(branch.id)}/preview-rebase`,
        { method: 'POST' },
      )
      setRebasePreview(p)
    } catch (e: any) {
      setRebasePreviewError(e.message || 'Branch já está atualizada com a Main')
    } finally {
      setLoadingRebasePreview(false)
    }
  }

  const handleConfirmRebase = async () => {
    if (!rebaseModalBranch) return
    setRebasing(true)
    try {
      await api(
        `/api/agents/${agent.id}/branches/${encodeURIComponent(rebaseModalBranch.id)}/rebase`,
        { method: 'POST' },
      )
      setRebaseModalBranch(null)
      setFeedbackMsg(
        `As alterações da Main foram trazidas para "${rebaseModalBranch.name}", mantendo as edições da branch.`,
      )
      await onRefresh()
    } catch (e: any) {
      setRebasePreviewError(e.message || 'Falha ao realizar rebase')
    } finally {
      setRebasing(false)
    }
  }

  const totalTraffic = activeBranches.reduce(
    (acc, b) => acc + (trafficDraft[b.id] ?? b.traffic_percentage ?? 0),
    0,
  )

  const handleSaveTraffic = async () => {
    setErrorMsg('')
    setSavingTraffic(true)
    try {
      const deployments = activeBranches.map((b) => ({
        branch_id: b.id,
        percentage: Number(trafficDraft[b.id] ?? b.traffic_percentage ?? 0),
      }))
      const res = await api<{ branches: AgentBranch[] }>(`/api/agents/${agent.id}/deployments`, {
        method: 'POST',
        body: JSON.stringify({ deployments }),
      })
      syncTrafficFromBranches(res.branches)
      setFeedbackMsg('Distribuição determinística de tráfego (100%) salva com sucesso.')
      await onRefresh()
    } catch (e: any) {
      setErrorMsg(e.message || 'A soma dos percentuais deve ser exatamente 100%')
    } finally {
      setSavingTraffic(false)
    }
  }

  if (!agent.versioning_enabled) {
    return (
      <div className="max-w-4xl mx-auto px-6 sm:px-10 py-8 space-y-6">
        <div className="bg-white border border-zinc-200 rounded-2xl p-6 sm:p-8 shadow-2xs space-y-6">
          <div className="flex items-start justify-between gap-4 flex-wrap">
            <div className="space-y-1.5">
              <span className="inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-[11px] font-semibold bg-zinc-100 text-zinc-800 border border-zinc-200">
                <GitBranch className="w-3.5 h-3.5" />
                Controle de versão
              </span>
              <h2 className="text-xl font-bold text-zinc-950">
                Experimente configurações com segurança usando branches, versões e divisão de tráfego
              </h2>
              <p className="text-xs text-zinc-500 max-w-2xl leading-relaxed">
                Crie branches isoladas, salve rascunhos por usuário/branch, faça merge ou rebase com
                resolução de conflitos e distribua o tráfego de chamadas ao vivo por percentual
                determinístico (ex: 90% Main / 10% Experimento).
              </p>
            </div>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3 text-xs">
            <div className="p-4 rounded-xl bg-zinc-50 border border-zinc-200/80 space-y-1">
              <div className="font-semibold text-zinc-900 flex items-center gap-1.5">
                <History className="w-3.5 h-3.5 text-zinc-700" />
                Snapshots imutáveis
              </div>
              <p className="text-zinc-500 text-[11px] leading-relaxed">
                Cada versão recebe um ID único (<code className="font-mono">agtvrsn_xxxx</code>)
                congelando prompt, voz, LLM, ferramentas, guardrails e procedimentos.
              </p>
            </div>

            <div className="p-4 rounded-xl bg-zinc-50 border border-zinc-200/80 space-y-1">
              <div className="font-semibold text-zinc-900 flex items-center gap-1.5">
                <GitBranch className="w-3.5 h-3.5 text-zinc-700" />
                Branches isoladas & Rebase
              </div>
              <p className="text-zinc-500 text-[11px] leading-relaxed">
                Crie branches (<code className="font-mono">agtbrch_xxxx</code>) a partir de qualquer
                versão, puxe atualizações da Main com Rebase e faça Merge com preview de conflitos.
              </p>
            </div>

            <div className="p-4 rounded-xl bg-zinc-50 border border-zinc-200/80 space-y-1">
              <div className="font-semibold text-zinc-900 flex items-center gap-1.5">
                <GitFork className="w-3.5 h-3.5 text-zinc-700" />
                Divisão de tráfego (100%)
              </div>
              <p className="text-zinc-500 text-[11px] leading-relaxed">
                Roteamento determinístico por conversa para rollouts graduais (5% → 25% → 50% → 100%)
                sem risco para a operação principal.
              </p>
            </div>
          </div>

          <div className="p-3.5 rounded-xl bg-amber-50/80 border border-amber-200/90 flex items-start gap-2.5 text-xs text-amber-900">
            <AlertTriangle className="w-4 h-4 text-amber-600 flex-shrink-0 mt-0.5" />
            <div>
              <span className="font-semibold">Atenção:</span> Uma vez habilitado em um agente, o
              controle de versão não pode ser desabilitado. Habilitar criará automaticamente a branch{' '}
              <strong className="font-semibold">Main</strong> com 100% do tráfego e a primeira versão
              imutável.
            </div>
          </div>

          {errorMsg && (
            <div className="p-3 rounded-xl bg-red-50 border border-red-200 text-xs text-red-700">
              {errorMsg}
            </div>
          )}

          <div className="flex items-center justify-between pt-2">
            <span className="text-[11px] text-zinc-400">
              {versions.length > 0
                ? `${versions.length} snapshot(s) anteriores serão vinculados à branch Main.`
                : 'O estado atual do agente será salvo como a versão inicial v1 da Main.'}
            </span>
            <Button onClick={handleEnableVersioning} disabled={enabling}>
              {enabling ? 'Habilitando…' : 'Habilitar Controle de Versão'}
            </Button>
          </div>
        </div>
      </div>
    )
  }

  const currentBranch =
    branches.find((b) => b.id === activeBranchId || b.name === activeBranchId) ||
    agent.current_branch ||
    branches[0]

  const mainBranch = branches.find((b) => b.is_main)
  const query = search.trim().toLowerCase()
  const displayedBranches = branches.filter(
    (b) =>
      (statusFilter === 'all' || (statusFilter === 'archived' ? b.archived : !b.archived)) &&
      (!query || b.name.toLowerCase().includes(query) || b.description.toLowerCase().includes(query)),
  )
  const isMerged = (b: AgentBranch) => Boolean(b.merged_version_id) && b.ahead_count === 0 && !b.is_main

  const openTraffic = () => {
    syncTrafficFromBranches(branches)
    setTrafficOpen(true)
  }

  const saveBranchText = async () => {
    if (!textEdit) return
    setSavingText(true)
    setErrorMsg('')
    try {
      await api(`/api/agents/${agent.id}/branches/${encodeURIComponent(textEdit.branch.id)}`, {
        method: 'PATCH',
        body: JSON.stringify(textEdit.field === 'name' ? { name: textEdit.value.trim() } : { description: textEdit.value.trim() }),
      })
      setTextEdit(null)
      await onRefresh()
    } catch (e: any) {
      setErrorMsg(e.message || 'Não foi possível salvar a branch')
      setTextEdit(null)
    } finally {
      setSavingText(false)
    }
  }

  const menuBranch = menu ? branches.find((b) => b.id === menu.id) : undefined
  const menuItem = 'w-full flex items-center gap-2.5 px-3 py-2 text-sm text-zinc-800 hover:bg-zinc-100 text-left disabled:opacity-40 disabled:pointer-events-none'
  const runMenu = (fn: () => void) => () => {
    setMenu(null)
    fn()
  }

  return (
    <div className="max-w-6xl mx-auto px-6 sm:px-10 py-8 space-y-5">
      <div className="flex flex-col lg:flex-row lg:items-center justify-between gap-4">
        <h2 className="text-2xl font-semibold tracking-tight text-zinc-950">Controle de versão</h2>
        <div className="flex items-center gap-2 flex-wrap">
          <Button variant="secondary" onClick={() => setGraphOpen(true)}>
            <History className="w-4 h-4" />
            Histórico de versões
          </Button>
          <Button variant="secondary" onClick={openTraffic}>
            <GitFork className="w-4 h-4" />
            Divisão do tráfego
          </Button>
          <Button onClick={() => openCreateBranchModal()}>
            <Plus className="w-4 h-4" />
            Criar branch
          </Button>
        </div>
      </div>

      {errorMsg && (
        <div className="px-4 py-3 rounded-xl bg-red-50 border border-red-200 text-sm text-red-800 flex items-center gap-2">
          <AlertTriangle className="w-4 h-4 flex-shrink-0" />
          <span className="flex-1">{errorMsg}</span>
          <button type="button" onClick={() => setErrorMsg('')} aria-label="Fechar aviso" className="text-red-700 hover:text-red-900">
            <X className="w-4 h-4" />
          </button>
        </div>
      )}
      {feedbackMsg && (
        <div className="px-4 py-3 rounded-xl bg-emerald-50 border border-emerald-200 text-sm text-emerald-800 flex items-center gap-2">
          <Check className="w-4 h-4 flex-shrink-0" />
          <span className="flex-1">{feedbackMsg}</span>
          <button type="button" onClick={() => setFeedbackMsg('')} aria-label="Fechar aviso" className="text-emerald-700 hover:text-emerald-900">
            <X className="w-4 h-4" />
          </button>
        </div>
      )}

      {viewingVersionId && (
        <div className="px-4 py-3 rounded-xl bg-amber-50 border border-amber-200 text-sm text-amber-900 flex items-center gap-3">
          <Eye className="w-4 h-4 flex-shrink-0" />
          <span className="flex-1">
            O editor está mostrando a versão <span className="font-mono text-xs">{viewingVersionId}</span>, somente para leitura.
          </span>
          <Button size="sm" variant="secondary" onClick={() => onSelectVersion(null)}>
            Voltar ao rascunho
          </Button>
        </div>
      )}

      {currentBranch && !currentBranch.is_main && (
        <div className="px-4 py-3 rounded-xl bg-zinc-100 border border-zinc-200 text-sm text-zinc-700 flex items-center gap-3">
          <GitBranch className="w-4 h-4 flex-shrink-0" />
          <span className="flex-1">
            Você está editando a branch <strong className="font-semibold text-zinc-900">{currentBranch.name}</strong>. O nome do agente e a
            situação ativo/inativo pertencem à Main.
          </span>
          <Button size="sm" variant="secondary" onClick={() => mainBranch && onSelectBranch(mainBranch.id)}>
            Ir para a Main
          </Button>
        </div>
      )}

      <div className="flex items-center gap-2">
        <div className="relative flex-1">
          <Search className="w-4 h-4 text-zinc-400 absolute left-3.5 top-1/2 -translate-y-1/2" />
          <input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Buscar branches…"
            aria-label="Buscar branches"
            className="w-full pl-10 pr-3 py-2.5 bg-white border border-zinc-200 rounded-xl text-sm text-zinc-900 placeholder:text-zinc-400 focus:outline-none focus:ring-1 focus:ring-zinc-900"
          />
        </div>
        <label className="flex items-center gap-2 pl-3 pr-1 py-1 border border-zinc-200 rounded-xl text-sm text-zinc-600 bg-white">
          Situação
          <select
            value={statusFilter}
            onChange={(e) => setStatusFilter(e.target.value as typeof statusFilter)}
            className="py-1.5 pl-1 pr-6 bg-transparent text-zinc-900 font-medium focus:outline-none cursor-pointer"
          >
            <option value="active">Ativas</option>
            <option value="archived">Arquivadas</option>
            <option value="all">Todas</option>
          </select>
        </label>
      </div>

      <div className="overflow-x-auto">
        <table className="w-full min-w-[860px] text-left text-sm">
          <thead>
            <tr className="text-zinc-500 border-b border-zinc-200">
              <th className="font-medium py-3 pl-3 pr-4">Nome</th>
              <th className="font-medium py-3 pr-4">Divisão de tráfego</th>
              <th className="font-medium py-3 pr-4">Conversas (7d)</th>
              <th className="font-medium py-3 pr-4">
                <span title="Versões que a branch está atrás (↓) e à frente (↑) da Main" className="underline decoration-dotted underline-offset-4 cursor-help">
                  Status
                </span>
              </th>
              <th className="font-medium py-3 pr-4">Criado por</th>
              <th className="font-medium py-3 pr-4">Atualizado</th>
              <th className="py-3 pr-2 w-20" />
            </tr>
          </thead>
          <tbody>
            {displayedBranches.map((b) => {
              const isActive = currentBranch?.id === b.id
              return (
                <tr key={b.id} className={`group border-b border-zinc-100 ${isActive ? 'bg-zinc-50' : 'hover:bg-zinc-50/70'} ${b.archived ? 'text-zinc-400' : ''}`}>
                  <td className="py-3.5 pl-3 pr-4">
                    <div className="flex items-center gap-2 min-w-0">
                      <button
                        type="button"
                        onClick={() => onSelectBranch(b.id)}
                        title={isActive ? 'Branch aberta no editor' : 'Abrir esta branch no editor'}
                        className={`font-medium truncate max-w-[240px] hover:underline underline-offset-4 ${b.archived ? 'text-zinc-500' : 'text-zinc-900'}`}
                      >
                        {b.name}
                      </button>
                      {isActive && <Check className="w-3.5 h-3.5 text-zinc-500 flex-shrink-0" aria-label="Aberta no editor" />}
                      {b.archived && <span className="px-2 py-0.5 rounded-md bg-zinc-100 text-zinc-600 text-xs font-medium">Arquivada</span>}
                      {!b.archived && !b.is_main && b.behind_count > 0 && (
                        <span className="px-2 py-0.5 rounded-md bg-amber-100 text-amber-800 text-xs font-medium">Desatualizada</span>
                      )}
                      {!b.archived && isMerged(b) && <span className="px-2 py-0.5 rounded-md bg-purple-100 text-purple-800 text-xs font-medium">Mesclada</span>}
                      {b.has_draft && <span className="px-2 py-0.5 rounded-md bg-zinc-100 text-zinc-700 text-xs font-medium">Rascunho</span>}
                    </div>
                    {b.description && <p className="text-xs text-zinc-500 truncate max-w-[360px] mt-0.5">{b.description}</p>}
                  </td>
                  <td className="py-3.5 pr-4 tabular-nums">
                    <span className={b.archived ? '' : 'text-zinc-900'}>{b.traffic_percentage}%</span>
                    {b.traffic_percentage > 0 && (
                      <span className="ml-2 px-2 py-0.5 rounded-full bg-emerald-100 text-emerald-800 text-xs font-medium">Ao vivo</span>
                    )}
                  </td>
                  <td className="py-3.5 pr-4 tabular-nums">{(b.conversations_7d ?? 0).toLocaleString('pt-BR')}</td>
                  <td className="py-3.5 pr-4 tabular-nums text-zinc-500">
                    {b.is_main ? (
                      '–'
                    ) : (
                      <span className="inline-flex items-center gap-2.5">
                        <span title={`${b.behind_count} ${b.behind_count === 1 ? 'versão' : 'versões'} atrás da Main`} className="inline-flex items-center gap-0.5">
                          {b.behind_count}
                          <ArrowDown className="w-3.5 h-3.5" />
                        </span>
                        <span title={`${b.ahead_count} ${b.ahead_count === 1 ? 'versão' : 'versões'} à frente da Main`} className="inline-flex items-center gap-0.5">
                          {b.ahead_count}
                          <ArrowUp className="w-3.5 h-3.5" />
                        </span>
                      </span>
                    )}
                  </td>
                  <td className="py-3.5 pr-4 truncate max-w-[220px]">{b.created_by || '–'}</td>
                  <td className="py-3.5 pr-4 whitespace-nowrap">{shortDate(b.updated_at)}</td>
                  <td className="py-3.5 pr-2">
                    <div className="flex items-center justify-end gap-0.5">
                      <button
                        type="button"
                        title="Histórico da branch"
                        aria-label={`Histórico da branch ${b.name}`}
                        onClick={() => setHistoryBranch(b)}
                        className="p-2 text-zinc-600 hover:text-zinc-900 hover:bg-zinc-200/60 rounded-lg"
                      >
                        <History className="w-4 h-4" />
                      </button>
                      <button
                        type="button"
                        title="Opções"
                        aria-label={`Opções da branch ${b.name}`}
                        aria-haspopup="menu"
                        onClick={(e) => {
                          const r = e.currentTarget.getBoundingClientRect()
                          setMenu({ id: b.id, top: r.bottom + 6, right: window.innerWidth - r.right })
                        }}
                        className="p-2 text-zinc-600 hover:text-zinc-900 hover:bg-zinc-200/60 rounded-lg"
                      >
                        <MoreHorizontal className="w-4 h-4" />
                      </button>
                    </div>
                  </td>
                </tr>
              )
            })}
            {displayedBranches.length === 0 && (
              <tr>
                <td colSpan={7} className="py-12 text-center text-sm text-zinc-500">
                  {query ? 'Nenhuma branch com esse nome.' : statusFilter === 'archived' ? 'Nenhuma branch arquivada.' : 'Nenhuma branch.'}
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>

      {menu &&
        menuBranch &&
        createPortal(
          <>
            <div className="fixed inset-0 z-40" onClick={() => setMenu(null)} />
            <div
              role="menu"
              style={{ top: Math.min(menu.top, window.innerHeight - 380), right: menu.right }}
              className="fixed z-50 w-72 py-1.5 bg-white border border-zinc-200 rounded-xl shadow-lg"
            >
              <button
                type="button"
                role="menuitem"
                className={menuItem}
                onClick={runMenu(() => {
                  copyCode(menuBranch.id)
                  setFeedbackMsg(`ID da branch copiado: ${menuBranch.id}`)
                })}
              >
                <Copy className="w-4 h-4 text-zinc-500" />
                Copiar ID da branch
              </button>
              {!menuBranch.is_main && (
                <button type="button" role="menuitem" className={menuItem} onClick={runMenu(() => setTextEdit({ branch: menuBranch, field: 'name', value: menuBranch.name }))}>
                  <Pencil className="w-4 h-4 text-zinc-500" />
                  Renomear branch
                </button>
              )}
              <button
                type="button"
                role="menuitem"
                className={menuItem}
                onClick={runMenu(() => setTextEdit({ branch: menuBranch, field: 'description', value: menuBranch.description }))}
              >
                <Pencil className="w-4 h-4 text-zinc-500" />
                Editar descrição
              </button>
              {!menuBranch.is_main && !menuBranch.archived && (
                <>
                  <button type="button" role="menuitem" className={menuItem} onClick={runMenu(() => openMergeModal(menuBranch))}>
                    <GitMerge className="w-4 h-4 text-zinc-500" />
                    Mesclar branch
                  </button>
                  <button type="button" role="menuitem" className={menuItem} disabled={menuBranch.behind_count === 0} onClick={runMenu(() => openRebaseModal(menuBranch))}>
                    <RefreshCw className="w-4 h-4 text-zinc-500" />
                    Puxar alterações da Main
                  </button>
                </>
              )}
              {!menuBranch.archived && (
                <button type="button" role="menuitem" className={menuItem} onClick={runMenu(openTraffic)}>
                  <ArrowUp className="w-4 h-4 text-zinc-500" />
                  {menuBranch.is_main ? 'Editar implantação' : 'Implantar'}
                </button>
              )}
              {!menuBranch.archived && (
                <button
                  type="button"
                  role="menuitem"
                  className={menuItem}
                  onClick={runMenu(() => openCreateBranchModal(menuBranch.head_version_id))}
                >
                  <GitFork className="w-4 h-4 text-zinc-500" />
                  Criar branch a partir desta
                </button>
              )}
              {menuBranch.has_draft && (
                <button type="button" role="menuitem" className={menuItem} onClick={runMenu(() => handleDiscardDraft(menuBranch))}>
                  <Trash2 className="w-4 h-4 text-zinc-500" />
                  Descartar rascunho
                </button>
              )}
              {!menuBranch.is_main && (
                <button type="button" role="menuitem" className={menuItem} onClick={runMenu(() => handleArchiveToggle(menuBranch))}>
                  {menuBranch.archived ? <ArchiveRestore className="w-4 h-4 text-zinc-500" /> : <Archive className="w-4 h-4 text-zinc-500" />}
                  {menuBranch.archived ? 'Restaurar' : 'Arquivar'}
                </button>
              )}
            </div>
          </>,
          document.body,
        )}

      <VersionHistoryDrawer
        branch={historyBranch}
        agentName={agent.name}
        entries={history.entries}
        loading={history.loading}
        liveVersionId={mainBranch?.head_version_id}
        onClose={() => setHistoryBranch(null)}
        onCompare={setCompareEntry}
        onOpenInEditor={(vId) => {
          setHistoryBranch(null)
          onSelectVersion(vId)
        }}
      />
      <VersionGraph
        open={graphOpen}
        branches={branches}
        entries={history.entries}
        loading={history.loading}
        onClose={() => setGraphOpen(false)}
        onCompare={setCompareEntry}
      />
      <VersionCompareModal
        agentId={agent.id}
        entry={compareEntry}
        onClose={() => setCompareEntry(null)}
        onOpenInEditor={(vId) => {
          setCompareEntry(null)
          setGraphOpen(false)
          setHistoryBranch(null)
          onSelectVersion(vId)
        }}
      />

      {/* Renomear branch / editar descrição */}
      <Modal open={textEdit !== null} onClose={() => setTextEdit(null)}>
        {textEdit && (
          <form
            className="p-6 space-y-4"
            onSubmit={(e) => {
              e.preventDefault()
              saveBranchText()
            }}
          >
            <h3 className="text-base font-semibold text-zinc-900">
              {textEdit.field === 'name' ? 'Renomear branch' : `Descrição da branch ${textEdit.branch.name}`}
            </h3>
            {textEdit.field === 'name' ? (
              <input
                autoFocus
                required
                maxLength={140}
                aria-label="Nome da branch"
                value={textEdit.value}
                onChange={(e) => setTextEdit({ ...textEdit, value: e.target.value })}
                className="w-full px-3 py-2 bg-white border border-zinc-200 rounded-lg text-sm text-zinc-900 focus:outline-none focus:ring-1 focus:ring-zinc-900"
              />
            ) : (
              <textarea
                autoFocus
                rows={3}
                aria-label="Descrição da branch"
                value={textEdit.value}
                onChange={(e) => setTextEdit({ ...textEdit, value: e.target.value })}
                className="w-full px-3 py-2 bg-white border border-zinc-200 rounded-lg text-sm text-zinc-900 focus:outline-none focus:ring-1 focus:ring-zinc-900"
              />
            )}
            <div className="flex justify-end gap-2">
              <Button type="button" variant="secondary" onClick={() => setTextEdit(null)}>
                Cancelar
              </Button>
              <Button type="submit" disabled={savingText}>
                {savingText ? 'Salvando…' : 'Salvar'}
              </Button>
            </div>
          </form>
        )}
      </Modal>

      {/* Divisão de tráfego */}
      <Modal open={trafficOpen} onClose={() => setTrafficOpen(false)} sizeClass="max-w-2xl">
        <div className="p-6 space-y-5">
          <div>
            <h3 className="text-base font-semibold text-zinc-900">Divisão do tráfego</h3>
            <p className="text-sm text-zinc-500 mt-1">
              Define que parte das chamadas cada branch atende. A mesma chamada sempre cai na mesma branch, e a soma precisa dar 100%.
            </p>
          </div>

          {activeBranches.length >= 2 && (
            <div className="flex items-center gap-2 flex-wrap">
              {[
                { label: '100% Main', main: 100, second: 0 },
                { label: '90% / 10%', main: 90, second: 10 },
                { label: '50% / 50%', main: 50, second: 50 },
              ].map((preset) => (
                <Button
                  key={preset.label}
                  size="sm"
                  variant="secondary"
                  onClick={() => {
                    const main = activeBranches.find((b) => b.is_main) || activeBranches[0]
                    const second = activeBranches.find((b) => b.id !== main.id && (trafficDraft[b.id] ?? 0) > 0) || activeBranches.find((b) => b.id !== main.id)
                    const next: Record<string, number> = {}
                    activeBranches.forEach((b) => {
                      next[b.id] = b.id === main.id ? preset.main : b.id === second?.id ? preset.second : 0
                    })
                    setTrafficDraft(next)
                  }}
                >
                  {preset.label}
                </Button>
              ))}
            </div>
          )}

          <div className="space-y-2 max-h-[46vh] overflow-y-auto">
            {activeBranches.map((b) => {
              const val = trafficDraft[b.id] ?? b.traffic_percentage ?? 0
              return (
                <div key={b.id} className="px-4 py-3 rounded-xl border border-zinc-200 flex items-center gap-4">
                  <div className="min-w-0 flex-1">
                    <span className="text-sm font-medium text-zinc-900 truncate block">{b.name}</span>
                    <span className="text-xs text-zinc-500">
                      {b.head_version_number ? `Versão ativa: v${b.head_version_number}` : 'Sem versão publicada'}
                    </span>
                  </div>
                  <input
                    type="range"
                    min={0}
                    max={100}
                    step={5}
                    value={val}
                    aria-label={`Tráfego da branch ${b.name}`}
                    onChange={(e) => setTrafficDraft((prev) => ({ ...prev, [b.id]: parseInt(e.target.value, 10) || 0 }))}
                    className="w-40 accent-zinc-900"
                  />
                  <div className="flex items-center gap-1">
                    <input
                      type="number"
                      min={0}
                      max={100}
                      value={val}
                      aria-label={`Percentual da branch ${b.name}`}
                      onChange={(e) =>
                        setTrafficDraft((prev) => ({ ...prev, [b.id]: Math.max(0, Math.min(100, parseInt(e.target.value, 10) || 0)) }))
                      }
                      className="w-16 px-2 py-1.5 bg-white border border-zinc-200 rounded-lg text-sm text-right tabular-nums text-zinc-900"
                    />
                    <span className="text-sm text-zinc-500">%</span>
                  </div>
                </div>
              )
            })}
          </div>

          <div className="flex items-center gap-3 pt-1">
            <span className={`text-sm tabular-nums ${totalTraffic === 100 ? 'text-zinc-600' : 'text-red-700 font-medium'}`}>
              Total: {totalTraffic}%{totalTraffic !== 100 && '. Ajuste para somar 100%.'}
            </span>
            <div className="ml-auto flex gap-2">
              <Button variant="secondary" onClick={() => setTrafficOpen(false)}>
                Cancelar
              </Button>
              <Button
                disabled={savingTraffic || totalTraffic !== 100}
                onClick={async () => {
                  await handleSaveTraffic()
                  setTrafficOpen(false)
                }}
              >
                {savingTraffic ? 'Salvando…' : 'Salvar divisão'}
              </Button>
            </div>
          </div>
        </div>
      </Modal>

      {/* MODAL 1: CRIAR NOVA BRANCH */}
      <Modal open={createBranchOpen} onClose={() => setCreateBranchOpen(false)}>
        <div className="p-6 space-y-4 text-xs">
          <h3 className="text-sm font-bold text-zinc-950">Criar nova branch</h3>
          <div>
            <label className="block font-semibold text-zinc-800 mb-1">
              Criar a partir da versão
            </label>
            <select
              value={newBranchParentVer}
              onChange={(e) => setNewBranchParentVer(e.target.value)}
              className="w-full px-3 py-2 bg-zinc-50 border border-zinc-200 rounded-xl font-mono text-zinc-900"
            >
              {versions.map((v) => (
                <option key={v.version_id || v.version} value={v.version_id || String(v.version)}>
                  {v.version_id} — v{v.version} ({v.branch_name || 'Main'})
                </option>
              ))}
            </select>
            <p className="text-[11px] text-zinc-400 mt-1">
              Branches podem ser criadas a partir de qualquer versão em qualquer branch existente.
            </p>
          </div>

          <div>
            <label className="block font-semibold text-zinc-800 mb-1">
              Nome da branch (máx. 140 caracteres)
            </label>
            <input
              type="text"
              maxLength={140}
              value={newBranchName}
              onChange={(e) => setNewBranchName(e.target.value)}
              placeholder="ex: experiment/novo-fluxo-saudacao"
              className="w-full px-3 py-2 bg-zinc-50 border border-zinc-200 rounded-xl font-mono text-zinc-900"
            />
            <p className="text-[11px] text-zinc-400 mt-1">
              Permitidos: letras, números e <code className="font-mono">() [] {'{}'} - / .</code>
            </p>
          </div>

          <div>
            <label className="block font-semibold text-zinc-800 mb-1">
              Descrição / Hipótese do experimento
            </label>
            <textarea
              rows={3}
              value={newBranchDesc}
              onChange={(e) => setNewBranchDesc(e.target.value)}
              placeholder="Descreva o objetivo desta branch, métricas de sucesso e alterações planejadas..."
              className="w-full px-3 py-2 bg-zinc-50 border border-zinc-200 rounded-xl text-zinc-900"
            />
          </div>

          <div className="flex justify-end gap-2 pt-2">
            <Button variant="secondary" onClick={() => setCreateBranchOpen(false)}>
              Cancelar
            </Button>
            <Button
              onClick={handleCreateBranch}
              disabled={creatingBranch || !newBranchName.trim()}
            >
              {creatingBranch ? 'Criando…' : 'Criar branch'}
            </Button>
          </div>
        </div>
      </Modal>

      {/* MODAL 2: COMITAR NOVA VERSÃO NA BRANCH */}
      <Modal open={commitModalOpen} onClose={() => setCommitModalOpen(false)}>
        <div className="p-6 space-y-4 text-xs">
          <h3 className="text-sm font-bold text-zinc-950">
            Comitar nova versão em &quot;{currentBranch?.name || 'Main'}&quot;
          </h3>
          <p className="text-zinc-600 leading-relaxed">
            Um novo snapshot imutável (<code className="font-mono">agtvrsn_xxxx</code>) será criado
            na branch <strong>{currentBranch?.name || 'Main'}</strong> e seu rascunho atual nesta
            branch será limpo automaticamente.
          </p>
          <div>
            <label className="block font-semibold text-zinc-800 mb-1">
              Descrição da versão (opcional)
            </label>
            <input
              type="text"
              value={commitMessage}
              onChange={(e) => setCommitMessage(e.target.value)}
              placeholder="ex: Ajuste na saudação e tempo de silêncio"
              className="w-full px-3 py-2 bg-zinc-50 border border-zinc-200 rounded-xl text-zinc-900"
            />
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Button variant="secondary" onClick={() => setCommitModalOpen(false)}>
              Cancelar
            </Button>
            <Button
              disabled={publishing}
              onClick={async () => {
                setCommitModalOpen(false)
                await onPublishToBranch(
                  currentBranch?.id || 'Main',
                  commitMessage.trim() || 'Nova versão publicada',
                )
              }}
            >
              Publicar versão
            </Button>
          </div>
        </div>
      </Modal>

      {/* MODAL 3: PREVIEW & MERGE DE BRANCHES */}
      <Modal open={Boolean(mergeModalBranch)} onClose={() => setMergeModalBranch(null)}>
        <div className="p-6 space-y-4 text-xs">
          <h3 className="text-sm font-bold text-zinc-950">
            Mesclar a branch &quot;{mergeModalBranch?.name || ''}&quot;
          </h3>
          <div>
            <label className="block font-semibold text-zinc-800 mb-1">
              Branch de destino
            </label>
            <select
              value={mergeTargetBranchId}
              onChange={async (e) => {
                const nextTgt = e.target.value
                setMergeTargetBranchId(nextTgt)
                if (mergeModalBranch) {
                  await loadMergePreview(mergeModalBranch.id, nextTgt, mergeForce)
                }
              }}
              className="w-full px-3 py-2 bg-zinc-50 border border-zinc-200 rounded-xl text-zinc-900 font-medium"
            >
              {activeBranches
                .filter((b) => b.id !== mergeModalBranch?.id)
                .map((b) => (
                  <option key={b.id} value={b.id}>
                    {b.name}{b.is_main ? ' (principal)' : ''}
                  </option>
                ))}
            </select>
          </div>

          <div className="space-y-2 pt-1">
            {!mergeModalBranch?.is_main && (
              <label className="flex items-center gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  checked={mergeArchiveSource}
                  onChange={(e) => setMergeArchiveSource(e.target.checked)}
                  className="rounded border-zinc-300 text-zinc-900"
                />
                <span>
                  Arquivar a branch de origem após o merge (transfere o tráfego para o destino)
                </span>
              </label>
            )}

            <label className="flex items-center gap-2 cursor-pointer">
              <input
                type="checkbox"
                checked={mergeForce}
                onChange={async (e) => {
                  const nextForce = e.target.checked
                  setMergeForce(nextForce)
                  if (mergeModalBranch) {
                    await loadMergePreview(mergeModalBranch.id, mergeTargetBranchId, nextForce)
                  }
                }}
                className="rounded border-zinc-300 text-zinc-900"
              />
              <span>
                Em caso de conflito, usar os valores da branch de origem
              </span>
            </label>
          </div>

          {loadingMergePreview && (
            <div className="p-4 rounded-xl bg-zinc-50 text-zinc-500 text-center">
              Calculando preview de alterações e conflitos…
            </div>
          )}

          {mergePreviewError && (
            <div className="p-3 rounded-xl bg-amber-50 border border-amber-200 text-amber-900">
              {mergePreviewError}
            </div>
          )}

          {mergePreview && (
            <div className="space-y-3">
              <div className="p-3 rounded-xl bg-zinc-50 border border-zinc-200 space-y-2">
                <div className="font-semibold text-zinc-900 flex items-center justify-between">
                  <span>Campos que serão atualizados ({mergePreview.overridden_fields.length})</span>
                  {mergePreview.conflicts.length > 0 && (
                    <span className="px-2 py-0.5 rounded-full bg-amber-100 text-amber-800 text-[10px]">
                      {mergePreview.conflicts.length} conflito(s) resolvido(s)
                    </span>
                  )}
                </div>
                <div className="max-h-44 overflow-y-auto divide-y divide-zinc-200/60">
                  {mergePreview.overridden_fields.map((f) => (
                    <div key={f.field} className="py-1.5 flex items-center justify-between gap-2">
                      <span className="font-medium text-zinc-800">{f.label}</span>
                      <span className="font-mono text-[10px] px-2 py-0.5 rounded bg-zinc-200/70 text-zinc-700">
                        Vencedor: {f.winner === 'source' ? mergePreview.source_branch_name : mergePreview.target_branch_name}
                      </span>
                    </div>
                  ))}
                </div>
              </div>
            </div>
          )}

          <div className="flex justify-end gap-2 pt-2">
            <Button variant="secondary" onClick={() => setMergeModalBranch(null)}>
              Cancelar
            </Button>
            <Button
              onClick={handleConfirmMerge}
              disabled={merging || !mergePreview?.can_merge}
            >
              {merging ? 'Mesclando…' : 'Mesclar branch'}
            </Button>
          </div>
        </div>
      </Modal>

      {/* MODAL 4: PREVIEW & REBASE COM A MAIN */}
      <Modal open={Boolean(rebaseModalBranch)} onClose={() => setRebaseModalBranch(null)}>
        <div className="p-6 space-y-4 text-xs">
          <h3 className="text-sm font-bold text-zinc-950">
            Puxar alterações da Main para &quot;{rebaseModalBranch?.name || ''}&quot;
          </h3>
          <p className="text-zinc-600 leading-relaxed">
            Traz as últimas alterações da branch <strong>Main</strong> para esta branch,
            preservando todas as configurações que já foram editadas diretamente nesta branch.
          </p>

          {loadingRebasePreview && (
            <div className="p-4 rounded-xl bg-zinc-50 text-zinc-500 text-center">
              Calculando preview do rebase…
            </div>
          )}

          {rebasePreviewError && (
            <div className="p-3 rounded-xl bg-amber-50 border border-amber-200 text-amber-900">
              {rebasePreviewError}
            </div>
          )}

          {rebasePreview && (
            <div className="p-3 rounded-xl bg-zinc-50 border border-zinc-200 space-y-2">
              <div className="font-semibold text-zinc-900">
                 Versão da Main: <code className="font-mono">{rebasePreview.main_version_id}</code>
              </div>
              <p className="text-zinc-600 text-[11px]">
                {rebasePreview.overridden_fields.length > 0
                  ? `${rebasePreview.overridden_fields.length} campo(s) atualizados na Main serão incorporados.`
                  : 'Sincronizará o ponteiro base com o topo atual da Main.'}
              </p>
              {rebasePreview.preserved_branch_fields.length > 0 && (
                <p className="text-emerald-700 text-[11px] font-medium">
                  Preservados da branch: {rebasePreview.preserved_branch_fields.join(', ')}
                </p>
              )}
            </div>
          )}

          <div className="flex justify-end gap-2 pt-2">
            <Button variant="secondary" onClick={() => setRebaseModalBranch(null)}>
              Cancelar
            </Button>
            <Button
              onClick={handleConfirmRebase}
              disabled={rebasing || !rebasePreview?.can_rebase}
            >
              {rebasing ? 'Atualizando…' : 'Puxar alterações'}
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  )
}
