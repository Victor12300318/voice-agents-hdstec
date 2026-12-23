import { useEffect, useState } from 'react'
import { NavLink, Navigate, Route, Routes, useLocation, useNavigate } from 'react-router-dom'
import { AnimatePresence, motion } from 'motion/react'
import { springTabPill, transitionPage } from './components/motion'
import {
  Home,
  FolderOpen,
  Wrench,
  ListTree,
  MessageSquare,
  BarChart2,
  Users,
  Search,
  AudioWaveform,
  PhoneCall,
  KeyRound,
  Lock,
  PanelLeft,
  MoreHorizontal,
  Activity,
  Plus,
  Radio,
} from 'lucide-react'
import { api, type Me, type Agent } from './api'
import Login from './pages/Login'
import Dashboard from './pages/Dashboard'
import Conversations from './pages/Conversations'
import LiveCalls from './pages/LiveCalls'
import Agents from './pages/Agents'
import AgentEditor from './pages/AgentEditor'
import AgentTest from './pages/AgentTest'
import SkillsPage from './pages/Skills'
import MCPsPage from './pages/MCPs'
import KnowledgeBases from './pages/KnowledgeBases'
import AnalyticsPage from './pages/Analytics'
import PhoneNumbersPage from './pages/PhoneNumbers'
import ApiTokensPage from './pages/ApiTokens'
import ObservabilityPage from './pages/Observability'
import CredentialsPage from './pages/Credentials'
import WorkspaceSettings from './pages/WorkspaceSettings'
import AccessLink from './pages/AccessLink'
import WorkspaceSwitcher from './components/WorkspaceSwitcher'
import AccountMenu from './components/AccountMenu'
import CommandPalette, { type PaletteItem } from './components/CommandPalette'
import BrandLogo from './components/BrandLogo'

const ORB_GRADIENTS = [
  'from-indigo-500 via-purple-400 to-sky-300',
  'from-emerald-500 via-teal-400 to-cyan-300',
  'from-blue-600 via-indigo-400 to-violet-300',
  'from-amber-500 via-orange-400 to-rose-300',
]

export default function App() {
  const [me, setMe] = useState<Me | null | undefined>(undefined)
  const [sidebarAgents, setSidebarAgents] = useState<Agent[]>([])
  const [sidebarCollapsed, setSidebarCollapsed] = useState(false)
  const [paletteOpen, setPaletteOpen] = useState(false)
  const location = useLocation()
  const navigate = useNavigate()

  const publicLink = location.pathname === '/convite' || location.pathname === '/senha'

  const loadMe = () =>
    api<Me>('/api/auth/me')
      .then((res) => {
        setMe(res)
        api<Agent[]>('/api/agents')
          .then((list) => setSidebarAgents(list || []))
          .catch(() => {})
      })
      .catch(() => {
        setMe(null)
      })

  useEffect(() => {
    if (!publicLink) loadMe()
  }, [])

  // ⌘K / Ctrl+K abre a paleta em qualquer tela; o editor do agente pede a abertura por evento.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        setPaletteOpen((v) => !v)
      }
    }
    const onOpen = () => setPaletteOpen(true)
    window.addEventListener('keydown', onKey)
    window.addEventListener('open-command-palette', onOpen)
    return () => {
      window.removeEventListener('keydown', onKey)
      window.removeEventListener('open-command-palette', onOpen)
    }
  }, [])

  // Atualiza a lista rápida de agentes na sidebar quando navega
  useEffect(() => {
    if (me) {
      api<Agent[]>('/api/agents')
        .then((list) => setSidebarAgents(list || []))
        .catch(() => {})
    }
  }, [location.pathname, me])

  // Links de convite e de senha abrem sem login (e mesmo com outra conta logada).
  if (location.pathname === '/convite') return <AccessLink kind="invite" />
  if (location.pathname === '/senha') return <AccessLink kind="password" />

  if (me === undefined) {
    return (
      <div className="min-h-screen flex items-center justify-center bg-white text-zinc-500 text-xs">
        <AudioWaveform className="w-4 h-4 animate-pulse text-zinc-400 mr-2" />
        Carregando plataforma…
      </div>
    )
  }

  if (me === null) return <Login onLogin={loadMe} />

  const logout = async () => {
    await api('/api/auth/logout', { method: 'POST' }).catch(() => {})
    setMe(null)
  }

  const isAdmin = me.role === 'admin'

  const paletteItems: PaletteItem[] = [
    { id: 'new-agent', group: 'Ações rápidas', label: 'Criar agente', icon: Plus, run: () => navigate('/agents?novo=1') },
    { id: 'all-agents', group: 'Ações rápidas', label: 'Todos os agentes', icon: Users, run: () => navigate('/agents') },
    ...sidebarAgents.map((a) => ({
      id: `agent-${a.id}`,
      group: 'Agentes',
      label: a.name,
      hint: a.active ? undefined : 'Inativo',
      keywords: a.id,
      icon: AudioWaveform,
      run: () => navigate(`/agents/${a.id}`),
    })),
    ...[
      { label: 'Início', path: '/dashboard', icon: Home },
      { label: 'Ao vivo', path: '/live', icon: Radio },
      { label: 'Conversas', path: '/conversations', icon: MessageSquare },
      { label: 'Base de conhecimento', path: '/knowledge', icon: FolderOpen },
      { label: 'Ferramentas', path: '/mcps', icon: Wrench },
      { label: 'Procedimentos', path: '/skills', icon: ListTree },
      { label: 'Analytics', path: '/analytics', icon: BarChart2 },
      { label: 'Telefonia', path: '/phone-numbers', icon: PhoneCall },
      { label: 'Membros e workspace', path: '/organization/settings', icon: Users },
      ...(isAdmin
        ? [
            { label: 'Segredos e conexões', path: '/organization/secrets', icon: Lock },
            { label: 'Tokens de API', path: '/organization/tokens', icon: KeyRound },
            { label: 'Observabilidade', path: '/organization/observability', icon: Activity },
          ]
        : []),
    ].map((p) => ({ id: `page-${p.path}`, group: 'Espaço de trabalho', label: p.label, icon: p.icon, run: () => navigate(p.path) })),
  ]
  const palette = <CommandPalette open={paletteOpen} onClose={() => setPaletteOpen(false)} items={paletteItems} />

  // Na tela de configuração de um Agente (/agents/:id), renderiza o workspace em tela cheia estilo ElevenLabs
  if (/^\/agents\/[^/]+$/.test(location.pathname)) {
    return (
      <>
        <Routes>
          <Route path="/agents/:id" element={<AgentEditor />} />
        </Routes>
        {palette}
      </>
    )
  }

  const configureItems = [
    { label: 'Base de conhecimento', path: '/knowledge', icon: FolderOpen },
    { label: 'Ferramentas', path: '/mcps', icon: Wrench },
    { label: 'Procedimentos', path: '/skills', icon: ListTree },
  ]

  const monitorItems = [
    { label: 'Ao vivo', path: '/live', icon: Radio },
    { label: 'Conversas', path: '/conversations', icon: MessageSquare },
    { label: 'Analytics', path: '/analytics', icon: BarChart2 },
  ]

  // Segredos, tokens e observabilidade são gestão do workspace: só administradores.
  const deployItems = [
    { label: 'Telefonia', path: '/phone-numbers', icon: PhoneCall },
    ...(isAdmin
      ? [
          { label: 'Segredos e conexões', path: '/organization/secrets', icon: Lock },
          { label: 'Tokens de API', path: '/organization/tokens', icon: KeyRound },
          { label: 'Observabilidade', path: '/organization/observability', icon: Activity },
        ]
      : []),
  ]

  const getPageTitle = () => {
    if (location.pathname.startsWith('/agents')) return 'Agentes'
    if (location.pathname.startsWith('/dashboard')) return 'Início'
    if (location.pathname.startsWith('/knowledge')) return 'Base de conhecimento'
    if (location.pathname.startsWith('/mcps')) return 'Ferramentas'
    if (location.pathname.startsWith('/skills')) return 'Procedimentos'
    if (location.pathname.startsWith('/live')) return 'Ao vivo'
    if (location.pathname.startsWith('/conversations')) return 'Conversas'
    if (location.pathname.startsWith('/analytics')) return 'Analytics'
    if (location.pathname.startsWith('/phone-numbers')) return 'Telefonia'
    if (location.pathname.startsWith('/organization/secrets')) return 'Segredos e conexões'
    if (location.pathname.startsWith('/organization/tokens')) return 'Tokens de API'
    if (location.pathname.startsWith('/organization/observability')) return 'Observabilidade'
    if (location.pathname.startsWith('/organization/settings')) return 'Membros e workspace'
    return 'Agentes'
  }

  return (
    <div className="flex h-screen overflow-hidden bg-white text-zinc-900 font-sans antialiased">
      {/* =====================================================================
          SIDEBAR DO WORKSPACE (Semelhante à Imagem 1, apenas com o que já temos funcionando)
         ===================================================================== */}
      <aside
        className={`${
          sidebarCollapsed ? 'w-14' : 'w-60'
        } flex-shrink-0 border-r border-zinc-200/80 bg-[#fbfbfb] flex flex-col justify-between select-none transition-all duration-200 overflow-y-auto`}
      >
        <div className="p-2.5 space-y-4">
          {/* Topo: Logo IIElevenLabs */}
          <div
            className={`flex items-center ${
              sidebarCollapsed ? 'justify-center py-1.5' : 'px-2.5 py-1.5 justify-between'
            }`}
          >
            <NavLink
              to="/agents"
              className="flex items-center rounded-md focus:outline-none focus-visible:ring-2 focus-visible:ring-zinc-900/20"
            >
              <BrandLogo collapsed={sidebarCollapsed} />
            </NavLink>
          </div>

          {/* Busca rápida "Pesquisar e criar [⌘][K]" */}
          {sidebarCollapsed ? (
            <div className="flex justify-center">
              <button
                type="button"
                onClick={() => setPaletteOpen(true)}
                title="Pesquisar e criar"
                className="w-9 h-9 rounded-xl bg-white border border-zinc-200/90 flex items-center justify-center text-zinc-500 hover:text-zinc-900 shadow-2xs"
              >
                <Search className="w-4 h-4" />
              </button>
            </div>
          ) : (
            <button
              type="button"
              onClick={() => setPaletteOpen(true)}
              className="w-full flex items-center justify-between px-2.5 py-1.5 bg-white border border-zinc-200/90 rounded-xl text-xs text-zinc-400 shadow-2xs hover:border-zinc-300"
            >
              <span className="flex items-center gap-2 truncate">
                <Search className="w-3.5 h-3.5 text-zinc-400 flex-shrink-0" />
                <span className="truncate">Pesquisar e criar</span>
              </span>
              <span className="flex items-center gap-0.5 text-[10px] font-mono flex-shrink-0">
                <kbd className="px-1 py-0.2 bg-zinc-100 border border-zinc-200 rounded text-zinc-500">⌘</kbd>
                <kbd className="px-1 py-0.2 bg-zinc-100 border border-zinc-200 rounded text-zinc-500">K</kbd>
              </span>
            </button>
          )}

          {/* Item: Início */}
          <div className="space-y-0.5">
            <NavLink
              to="/dashboard"
              title="Início"
              className={({ isActive }) =>
                `relative flex items-center ${
                  sidebarCollapsed ? 'justify-center py-2' : 'gap-2.5 px-2.5 py-1.5'
                } rounded-xl text-xs transition-colors ${
                  isActive
                    ? 'text-zinc-950 font-semibold'
                    : 'text-zinc-600 hover:bg-zinc-100/80 hover:text-zinc-900'
                }`
              }
            >
              {({ isActive }) => (
                <>
                  {isActive && (
                    <motion.span
                      layoutId="sidebar-active-pill"
                      transition={springTabPill}
                      className="absolute inset-0 rounded-xl bg-zinc-200/75"
                      aria-hidden="true"
                    />
                  )}
                  <Home className="relative z-10 w-4 h-4 text-zinc-500 flex-shrink-0" />
                  {!sidebarCollapsed && <span className="relative z-10">Início</span>}
                </>
              )}
            </NavLink>
          </div>

          {/* Grupo: Agentes (lista rápida dos agentes reais + "••• Mais" para ir à tabela de Agentes) */}
          <div className="space-y-0.5">
            {!sidebarCollapsed && (
              <NavLink
                to="/agents"
                className="px-2.5 text-[11px] font-medium text-zinc-400 hover:text-zinc-700 block mb-1"
              >
                Agentes
              </NavLink>
            )}

            {sidebarAgents.slice(0, 4).map((ag, idx) => {
              const grad = ORB_GRADIENTS[idx % ORB_GRADIENTS.length]
              return (
                <NavLink
                  key={ag.id}
                  to={`/agents/${ag.id}`}
                  title={ag.name}
                  className={`flex items-center ${
                    sidebarCollapsed ? 'justify-center py-2' : 'gap-2.5 px-2.5 py-1.5'
                  } rounded-xl text-xs text-zinc-700 hover:bg-zinc-100 hover:text-zinc-950 transition-colors`}
                >
                  <div
                    className={`w-4 h-4 rounded-full bg-gradient-to-tr ${grad} flex-shrink-0 shadow-2xs`}
                    aria-hidden="true"
                  />
                  {!sidebarCollapsed && <span className="truncate">{ag.name}</span>}
                </NavLink>
              )
            })}

            <NavLink
              to="/agents"
              end
              title="Todos os agentes"
              className={({ isActive }) =>
                `relative flex items-center ${
                  sidebarCollapsed ? 'justify-center py-2' : 'gap-2.5 px-2.5 py-1.5'
                } rounded-xl text-xs transition-colors ${
                  isActive
                    ? 'text-zinc-950 font-semibold'
                    : 'text-zinc-600 hover:bg-zinc-100/80 hover:text-zinc-900'
                }`
              }
            >
              {({ isActive }) => (
                <>
                  {isActive && (
                    <motion.span
                      layoutId="sidebar-active-pill"
                      transition={springTabPill}
                      className="absolute inset-0 rounded-xl bg-zinc-200/75"
                      aria-hidden="true"
                    />
                  )}
                  <MoreHorizontal className="relative z-10 w-4 h-4 text-zinc-500 flex-shrink-0" />
                  {!sidebarCollapsed && <span className="relative z-10">Mais</span>}
                </>
              )}
            </NavLink>
          </div>

          {/* Grupo: Configurar */}
          <div className="space-y-0.5">
            {!sidebarCollapsed && (
              <span className="px-2.5 text-[11px] font-medium text-zinc-400 block mb-1">
                Configurar
              </span>
            )}
            {configureItems.map((item) => {
              const Icon = item.icon
              return (
                <NavLink
                  key={item.path}
                  to={item.path}
                  title={item.label}
                  className={({ isActive }) =>
                    `relative flex items-center ${
                      sidebarCollapsed ? 'justify-center py-2' : 'gap-2.5 px-2.5 py-1.5'
                    } rounded-xl text-xs transition-colors ${
                      isActive
                        ? 'text-zinc-950 font-semibold'
                        : 'text-zinc-600 hover:bg-zinc-100/80 hover:text-zinc-900'
                    }`
                  }
                >
                  {({ isActive }) => (
                    <>
                      {isActive && (
                        <motion.span
                          layoutId="sidebar-active-pill"
                          transition={springTabPill}
                          className="absolute inset-0 rounded-xl bg-zinc-200/75"
                          aria-hidden="true"
                        />
                      )}
                      <Icon className="relative z-10 w-4 h-4 text-zinc-500 flex-shrink-0" />
                      {!sidebarCollapsed && (
                        <span className="relative z-10 truncate">{item.label}</span>
                      )}
                    </>
                  )}
                </NavLink>
              )
            })}
          </div>

          {/* Grupo: Monitorar */}
          <div className="space-y-0.5">
            {!sidebarCollapsed && (
              <span className="px-2.5 text-[11px] font-medium text-zinc-400 block mb-1">
                Monitorar
              </span>
            )}
            {monitorItems.map((item) => {
              const Icon = item.icon
              return (
                <NavLink
                  key={item.path}
                  to={item.path}
                  title={item.label}
                  className={({ isActive }) =>
                    `relative flex items-center ${
                      sidebarCollapsed ? 'justify-center py-2' : 'gap-2.5 px-2.5 py-1.5'
                    } rounded-xl text-xs transition-colors ${
                      isActive
                        ? 'text-zinc-950 font-semibold'
                        : 'text-zinc-600 hover:bg-zinc-100/80 hover:text-zinc-900'
                    }`
                  }
                >
                  {({ isActive }) => (
                    <>
                      {isActive && (
                        <motion.span
                          layoutId="sidebar-active-pill"
                          transition={springTabPill}
                          className="absolute inset-0 rounded-xl bg-zinc-200/75"
                          aria-hidden="true"
                        />
                      )}
                      <Icon className="relative z-10 w-4 h-4 text-zinc-500 flex-shrink-0" />
                      {!sidebarCollapsed && (
                        <span className="relative z-10 truncate">{item.label}</span>
                      )}
                    </>
                  )}
                </NavLink>
              )
            })}
          </div>

          {/* Grupo: Implantar */}
          <div className="space-y-0.5">
            {!sidebarCollapsed && (
              <span className="px-2.5 text-[11px] font-medium text-zinc-400 block mb-1">
                Implantar
              </span>
            )}
            {deployItems.map((item) => {
              const Icon = item.icon
              return (
                <NavLink
                  key={item.path}
                  to={item.path}
                  title={item.label}
                  className={({ isActive }) =>
                    `relative flex items-center ${
                      sidebarCollapsed ? 'justify-center py-2' : 'gap-2.5 px-2.5 py-1.5'
                    } rounded-xl text-xs transition-colors ${
                      isActive
                        ? 'text-zinc-950 font-semibold'
                        : 'text-zinc-600 hover:bg-zinc-100/80 hover:text-zinc-900'
                    }`
                  }
                >
                  {({ isActive }) => (
                    <>
                      {isActive && (
                        <motion.span
                          layoutId="sidebar-active-pill"
                          transition={springTabPill}
                          className="absolute inset-0 rounded-xl bg-zinc-200/75"
                          aria-hidden="true"
                        />
                      )}
                      <Icon className="relative z-10 w-4 h-4 text-zinc-500 flex-shrink-0" />
                      {!sidebarCollapsed && (
                        <span className="relative z-10 truncate">{item.label}</span>
                      )}
                    </>
                  )}
                </NavLink>
              )
            })}
          </div>
        </div>

        {/* Rodapé da Sidebar: workspace atual e troca de workspace */}
        <WorkspaceSwitcher me={me} collapsed={sidebarCollapsed} />
      </aside>

      {/* =====================================================================
          ÁREA PRINCIPAL (TOP BAR + CONTEÚDO)
         ===================================================================== */}
      <div className="flex-1 flex flex-col min-w-0 bg-white overflow-hidden">
        {/* Top Bar minimalista igual à Imagem 1 */}
        <header className="h-13 px-4 sm:px-6 border-b border-zinc-200/80 flex items-center justify-between flex-shrink-0 bg-white z-20">
          <div className="flex items-center gap-2.5">
            <button
              type="button"
              onClick={() => setSidebarCollapsed(!sidebarCollapsed)}
              title="Alternar barra lateral"
              className="p-1.5 text-zinc-500 hover:text-zinc-900 hover:bg-zinc-100 rounded-lg transition-colors"
            >
              <PanelLeft className="w-4 h-4" />
            </button>
            <span className="text-xs font-medium text-zinc-800">{getPageTitle()}</span>
          </div>

          <AccountMenu me={me} onLogout={logout} onChanged={loadMe} />
        </header>

        {/* Conteúdo da Página */}
        <main className="flex-1 p-6 sm:p-8 overflow-y-auto bg-white">
          <AnimatePresence mode="wait">
            <motion.div
              key={
                location.pathname.startsWith('/conversations')
                  ? '/conversations'
                  : location.pathname.startsWith('/live')
                    ? '/live'
                    : location.pathname
              }
              initial={{ opacity: 0, y: 6 }}
              animate={{ opacity: 1, y: 0 }}
              exit={{ opacity: 0, transition: { duration: 0.12 } }}
              transition={transitionPage}
            >
              <Routes location={location}>
                <Route path="/dashboard" element={<Dashboard />} />
                <Route path="/conversations" element={<Conversations />} />
                <Route path="/conversations/:id" element={<Conversations />} />
                <Route path="/live" element={<LiveCalls isAdmin={isAdmin} />} />
                <Route path="/live/:id" element={<LiveCalls isAdmin={isAdmin} />} />
                <Route path="/agents" element={<Agents />} />
                <Route path="/agents/:id" element={<AgentEditor />} />
                <Route path="/agents/:id/test" element={<AgentTest />} />
                <Route path="/skills" element={<SkillsPage />} />
                <Route path="/mcps" element={<MCPsPage />} />
                <Route path="/knowledge" element={<KnowledgeBases />} />
                <Route path="/phone-numbers" element={<PhoneNumbersPage />} />
                <Route path="/analytics" element={<AnalyticsPage />} />
                <Route
                  path="/organization/settings"
                  element={<WorkspaceSettings key={me.organization.id} me={me} onChanged={loadMe} />}
                />
                {isAdmin && <Route path="/organization/secrets" element={<CredentialsPage />} />}
                {isAdmin && <Route path="/organization/tokens" element={<ApiTokensPage />} />}
                {isAdmin && <Route path="/organization/observability" element={<ObservabilityPage />} />}
                <Route path="*" element={<Navigate to="/agents" replace />} />
              </Routes>
            </motion.div>
          </AnimatePresence>
        </main>
      </div>
      {palette}
    </div>
  )
}
