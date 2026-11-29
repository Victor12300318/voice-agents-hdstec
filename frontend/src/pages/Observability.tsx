import { useEffect, useState } from 'react'
import { Activity, Check, AlertTriangle } from 'lucide-react'
import Button from '../components/Button'
import Toggle from '../components/Toggle'
import { api } from '../api'

type LastStatus = { ok?: boolean; at?: string; conversation_id?: string; error?: string }

type Settings = {
  enabled: boolean
  host: string
  public_key: string
  has_secret_key: boolean
  send_content: boolean
  include_tests: boolean
  last_status: LastStatus | null
}

const HOSTS = [
  { label: 'Langfuse Cloud (Europa)', value: 'https://cloud.langfuse.com' },
  { label: 'Langfuse Cloud (EUA)', value: 'https://us.cloud.langfuse.com' },
]

const inputClass =
  'w-full px-3 py-2 bg-white border border-zinc-200 rounded-lg text-sm text-zinc-900 focus:outline-none focus:ring-1 focus:ring-zinc-900'

export default function ObservabilityPage() {
  const [loaded, setLoaded] = useState<Settings | null>(null)
  const [enabled, setEnabled] = useState(false)
  const [host, setHost] = useState('')
  const [publicKey, setPublicKey] = useState('')
  const [secretKey, setSecretKey] = useState('')
  const [sendContent, setSendContent] = useState(false)
  const [includeTests, setIncludeTests] = useState(false)
  const [busy, setBusy] = useState<'' | 'save' | 'test' | 'send'>('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [days, setDays] = useState(7)

  const apply = (s: Settings) => {
    setLoaded(s)
    setEnabled(s.enabled)
    setHost(s.host || '')
    setPublicKey(s.public_key || '')
    setSecretKey('')
    setSendContent(s.send_content)
    setIncludeTests(s.include_tests)
  }

  const load = () =>
    api<Settings>('/api/integrations/langfuse')
      .then(apply)
      .catch((err) => setError((err as Error).message || 'Não foi possível carregar a configuração.'))

  useEffect(() => {
    load()
  }, [])

  const body = () => ({
    enabled,
    host: host.trim(),
    public_key: publicKey.trim(),
    secret_key: secretKey.trim(),
    send_content: sendContent,
    include_tests: includeTests,
  })

  const run = async (kind: 'save' | 'test' | 'send', fn: () => Promise<void>) => {
    setBusy(kind)
    setError('')
    setNotice('')
    try {
      await fn()
    } catch (err) {
      setError((err as Error).message || 'Não foi possível concluir.')
    } finally {
      setBusy('')
    }
  }

  const save = () =>
    run('save', async () => {
      apply(await api<Settings>('/api/integrations/langfuse', { method: 'PUT', body: JSON.stringify(body()) }))
      setNotice('Configuração salva.')
    })

  const test = () =>
    run('test', async () => {
      const res = await api<{ ok: boolean; project?: string; error?: string }>('/api/integrations/langfuse/test', {
        method: 'POST',
        body: JSON.stringify(body()),
      })
      if (!res.ok) throw new Error(res.error || 'O Langfuse recusou a conexão.')
      setNotice(res.project ? `Conexão feita com o projeto "${res.project}".` : 'Conexão feita.')
    })

  const sendPast = () =>
    run('send', async () => {
      const res = await api<{ queued: number }>('/api/integrations/langfuse/send', {
        method: 'POST',
        body: JSON.stringify({ days }),
      })
      setNotice(
        res.queued > 0
          ? `${res.queued} conversas entraram na fila de envio. Recarregue em alguns minutos para ver o resultado.`
          : 'Não há conversas pendentes nesse período.',
      )
    })

  const last = loaded?.last_status && loaded.last_status.at ? loaded.last_status : null
  const dirty =
    !!loaded &&
    (enabled !== loaded.enabled ||
      host.trim() !== (loaded.host || '') ||
      publicKey.trim() !== (loaded.public_key || '') ||
      secretKey.trim() !== '' ||
      sendContent !== loaded.send_content ||
      includeTests !== loaded.include_tests)

  return (
    <div className="max-w-3xl mx-auto space-y-6">
      <div className="border-b border-zinc-200/80 pb-5">
        <h1 className="text-2xl font-semibold tracking-tight text-zinc-900 flex items-center gap-2">
          <Activity className="w-6 h-6 text-zinc-700" />
          Observabilidade
        </h1>
        <p className="text-sm text-zinc-500 mt-1">
          Envia cada conversa encerrada para o seu Langfuse: latência de cada resposta, ferramentas chamadas e seus
          erros, motivo do encerramento, tokens e custo.
        </p>
      </div>

      {error && (
        <div role="alert" className="flex items-start gap-2 rounded-xl border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-800">
          <AlertTriangle className="w-4 h-4 mt-0.5 flex-shrink-0" />
          <span>{error}</span>
        </div>
      )}
      {notice && (
        <div role="status" className="flex items-start gap-2 rounded-xl border border-emerald-200 bg-emerald-50 px-4 py-3 text-sm text-emerald-800">
          <Check className="w-4 h-4 mt-0.5 flex-shrink-0" />
          <span>{notice}</span>
        </div>
      )}

      <section className="bg-white border border-zinc-200/80 rounded-2xl p-5 space-y-5">
        <div className="flex items-center justify-between gap-4">
          <div>
            <h2 className="text-sm font-semibold text-zinc-900">Langfuse</h2>
            <p className="text-sm text-zinc-500">Ligado, toda conversa encerrada é enviada automaticamente.</p>
          </div>
          <Toggle checked={enabled} onChange={setEnabled} label="Enviar conversas ao Langfuse" disabled={!loaded} />
        </div>

        <div className="space-y-1.5">
          <label htmlFor="lf-host" className="text-sm font-medium text-zinc-800">
            Host
          </label>
          <input
            id="lf-host"
            value={host}
            onChange={(e) => setHost(e.target.value)}
            placeholder="https://cloud.langfuse.com"
            className={inputClass}
            autoComplete="off"
          />
          <div className="flex flex-wrap gap-2 pt-1">
            {HOSTS.map((h) => (
              <button
                key={h.value}
                type="button"
                onClick={() => setHost(h.value)}
                className="px-2.5 py-1 rounded-full border border-zinc-200 text-xs text-zinc-700 hover:bg-zinc-50"
              >
                {h.label}
              </button>
            ))}
            <span className="text-xs text-zinc-500 self-center">ou o endereço do seu Langfuse próprio</span>
          </div>
        </div>

        <div className="grid sm:grid-cols-2 gap-4">
          <div className="space-y-1.5">
            <label htmlFor="lf-pk" className="text-sm font-medium text-zinc-800">
              Chave pública
            </label>
            <input
              id="lf-pk"
              value={publicKey}
              onChange={(e) => setPublicKey(e.target.value)}
              placeholder="pk-lf-..."
              className={`${inputClass} font-mono`}
              autoComplete="off"
            />
          </div>
          <div className="space-y-1.5">
            <label htmlFor="lf-sk" className="text-sm font-medium text-zinc-800">
              Chave secreta
            </label>
            <input
              id="lf-sk"
              type="password"
              value={secretKey}
              onChange={(e) => setSecretKey(e.target.value)}
              placeholder={loaded?.has_secret_key ? 'Gravada. Preencha só para trocar.' : 'sk-lf-...'}
              className={`${inputClass} font-mono`}
              autoComplete="new-password"
            />
          </div>
        </div>

        <div className="space-y-4 border-t border-zinc-100 pt-4">
          <div className="flex items-start justify-between gap-4">
            <div>
              <p className="text-sm font-medium text-zinc-800">Enviar o conteúdo das conversas</p>
              <p className="text-sm text-zinc-500">
                Inclui a transcrição, o telefone de quem ligou e os dados que as ferramentas recebem e devolvem (CPF,
                cadastro). Desligado, vão só nomes, tempos, erros, tokens e custos.
              </p>
            </div>
            <Toggle checked={sendContent} onChange={setSendContent} label="Enviar o conteúdo das conversas" />
          </div>
          <div className="flex items-start justify-between gap-4">
            <div>
              <p className="text-sm font-medium text-zinc-800">Enviar conversas de teste</p>
              <p className="text-sm text-zinc-500">No Langfuse elas ficam no ambiente "test", separadas da produção.</p>
            </div>
            <Toggle checked={includeTests} onChange={setIncludeTests} label="Enviar conversas de teste" />
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2 border-t border-zinc-100 pt-4">
          <Button onClick={save} disabled={!loaded || !dirty || busy !== ''}>
            {busy === 'save' ? 'Salvando...' : 'Salvar'}
          </Button>
          <Button variant="secondary" onClick={test} disabled={!loaded || busy !== ''}>
            {busy === 'test' ? 'Testando...' : 'Testar conexão'}
          </Button>
        </div>
      </section>

      <section className="bg-white border border-zinc-200/80 rounded-2xl p-5 space-y-3">
        <h2 className="text-sm font-semibold text-zinc-900">Último envio</h2>
        {!last ? (
          <p className="text-sm text-zinc-500">Nenhuma conversa enviada ainda.</p>
        ) : (
          <div className="text-sm space-y-1">
            <p className={last.ok ? 'text-emerald-700' : 'text-red-700'}>
              {last.ok ? 'Enviado com sucesso' : 'Falhou'} em {new Date(last.at as string).toLocaleString('pt-BR')}
            </p>
            {last.conversation_id && (
              <p className="text-zinc-600">
                Conversa{' '}
                <a href={`/conversations/${last.conversation_id}`} className="font-mono text-xs underline">
                  {last.conversation_id}
                </a>
              </p>
            )}
            {last.error && <p className="text-red-700 break-words">{last.error}</p>}
          </div>
        )}
      </section>

      <section className="bg-white border border-zinc-200/80 rounded-2xl p-5 space-y-3">
        <h2 className="text-sm font-semibold text-zinc-900">Enviar conversas anteriores</h2>
        <p className="text-sm text-zinc-500">
          Envia as conversas já encerradas que ainda não foram para o Langfuse. Cada conversa é enviada uma única vez.
        </p>
        <div className="flex flex-wrap items-center gap-2">
          <select
            value={days}
            onChange={(e) => setDays(Number(e.target.value))}
            aria-label="Período"
            className="px-3 py-2 bg-white border border-zinc-200 rounded-lg text-sm text-zinc-900"
          >
            <option value={1}>Último dia</option>
            <option value={7}>Últimos 7 dias</option>
            <option value={30}>Últimos 30 dias</option>
            <option value={90}>Últimos 90 dias</option>
          </select>
          <Button variant="secondary" onClick={sendPast} disabled={!loaded?.enabled || dirty || busy !== ''}>
            {busy === 'send' ? 'Enfileirando...' : 'Enviar'}
          </Button>
          {loaded && !loaded.enabled && <span className="text-xs text-zinc-500">Ligue e salve a integração primeiro.</span>}
        </div>
      </section>
    </div>
  )
}
