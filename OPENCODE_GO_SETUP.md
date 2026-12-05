# GoModel + OpenCode Go — Runbook do fork `romeci/GoModel`

Documentação operacional **deste fork/deploy**. A documentação genérica do GoModel
fica em `docs/guides/opencode-and-other-agents.mdx` (upstream) — não foi alterada.

> Regras de segurança: nunca registrar master key, token do GitHub/Easypanel ou
> as chaves `oc_sk_...` neste arquivo. Use `<MASTER_KEY>` / `<TOKEN>` nos exemplos.

---

## 1. Fluxo e responsabilidades

```
OpenCode (Desktop)
  ├─ provider "gomodel"  → https://gomodel.romeci.com.br/v1   (baseURL termina em /v1)
  ├─ plugin rsrouter-usage → GET /admin/provider-credentials/opencode-usage (a cada 60 s)
  └─ master key do GoModel no config local
        ↓
GoModel (ferramentas/gomodel no Easypanel)
  ├─ roteamento/failover + rotação de 3 chaves do provedor opencode_go
  ├─ rastreador em memória: qual chave a última requisição usou
  └─ SQLite /app/data/gomodel.db  (volume gomodel_data)
        ↓
OpenCode Zen Go (https://opencode.ai/zen/go/v1)
```

O widget **não consulta o OpenCode Zen diretamente**. Ele consulta o GoModel, que
faz o probe das 3 chaves e devolve a cota da chave relevante.

---

## 2. Estado atual (fonte da verdade)

| Item | Valor |
|---|---|
| Repositório | `https://github.com/romeci/GoModel.git` |
| Branch | `rs/quota` (base: tag `v0.2.10`) |
| Commit deployado | `0ddffb52` |
| Serviço Easypanel | projeto `ferramentas`, serviço `gomodel` |
| Build | `Dockerfile` (git source, `ref: rs/quota`) |
| Persistência | volume `gomodel_data` em `/app/data`; `STORAGE_TYPE=sqlite`, `SQLITE_PATH=/app/data/gomodel.db` |
| Domínio | `https://gomodel.romeci.com.br` |
| Replicas | 1, `zeroDowntime: true` |

Qualquer `forceRebuild` pega o HEAD de `rs/quota`. Se o commit não estiver no
remoto, o deploy volta para um código antigo — conferir com `git ls-remote`.

---

## 3. O que é configuração nativa do GoModel

Não exigiu alteração de código:

- Provider `opencode_go` com **3 API keys** cadastradas nas credenciais do provedor
  (dashboard → Provider Credentials). Rotação automática **round-robin**.
- **Session-sticky API keys: DESLIGADO** — por isso a chave muda entre
  requisições/attempts, e por isso o widget precisa do rastreador.
- Base URL do provedor: `https://opencode.ai/zen/go/v1` (descoberta automática).
- API OpenAI-compatível em `/v1`, admin endpoints habilitados
  (`ADMIN_ENDPOINTS_ENABLED=true`, `ADMIN_UI_ENABLED=true`), SQLite em volume.
- GoModel como gateway: o cliente só conhece a master key do gateway, nunca as
  chaves `oc_sk_...`.

---

## 4. O que é patch deste fork (não existe no upstream)

| Commit | Arquivos | Finalidade |
|---|---|---|
| `4e7ef402` | `internal/admin/handler_opencode_usage.go`, `routes.go` | Endpoint `GET /admin/provider-credentials/opencode-usage` |
| `b06138b5` | `Dockerfile`, `.dockerignore` | Build do dashboard (frontend) dentro da imagem; o `dist` é gitignored |
| `f657d971` | `internal/llmclient/client_do.go` + teste | Retry do stream **antes** de emitir bytes, com troca de chave |
| `0ddffb52` | `internal/providers/last_key.go`, `compatible_provider.go`, handler de cota, testes, `routes_test.go` | Rastrear a chave usada e mostrar a cota da conta em uso |

Se fizer `pull`/rebase do `ENTERPILOT/GoModel`, esses patches **não vêm junto**.
Reaplicar nesta ordem:

```bash
git cherry-pick 4e7ef402 b06138b5 f657d971 0ddffb52
```

Testes de validação após reaplicar:

```bash
go test ./internal/providers/... ./internal/admin/... \
        ./internal/llmclient/... ./internal/providers/openai/...
```

---

## 5. Endpoint de cota — contrato

`GET /admin/provider-credentials/opencode-usage` (Bearer `<MASTER_KEY>`).
Resposta resumida (prefixes mascarados; valores reais variam):

```json
{
  "provider": "OpenCode Go",
  "queried_key": { "name": "Opencode Go", "prefix": "oc_s****oNOn" },
  "usage": { "usage": {
    "rolling": { "percent": 0 },
    "weekly":  { "percent": 66 },
    "monthly": { "percent": 33 }
  }},
  "note": "Quota of the opencode_go key the gateway last used; falls back to the key with the most remaining quota.",
  "attempts": [
    { "prefix": "oc_s****cOmd", "rolling_percent": 0, "weekly_percent": 3,  "monthly_percent": 100 },
    { "prefix": "oc_s****NAeP", "rolling_percent": 0, "weekly_percent": 5,  "monthly_percent": 100 },
    { "prefix": "oc_s****oNOn", "rolling_percent": 0, "weekly_percent": 66, "monthly_percent": 33 }
  ]
}
```

Regras de seleção (`selectOpenCodeUsage`):

1. Probes com erro são descartados.
2. Chaves com `monthly >= 100` **nunca** são escolhidas enquanto existir uma com saldo.
3. Entre as chaves com saldo, ganha a que o gateway usou por último (rastreador).
4. Com rastreador vazio (logo após restart/deploy), ganha a de **maior saldo**
   (`lessConsumed`) — nunca a mais consumida.

---

## 6. Rastreador da chave em uso

- `internal/providers/last_key.go`: mapa em memória `provider → key`, protegido
  por `RWMutex`. Chaves nunca são logadas nem devolvidas ao cliente.
- `internal/providers/openai/compatible_provider.go`: o `headerSetter` chama
  `RecordKeyUse` com a chave resolvida por `NextForContext` (ou a chave fixada
  do contexto). Registra sob o nome amigável **e** o tipo (`opencode_go`).
- Como o setter roda a cada attempt HTTP, após um retry a última chave gravada
  é a que funcionou.
- **Não é persistente**: reiniciar o container zera o mapa. Isso é aceitável —
  o fallback do item 5 mantém a cota correta, e a próxima requisição real
  repopula o rastreador.

---

## 7. Por que o retry de stream foi necessário

O OpenCode envia requisições **streaming**. O `llmclient` tinha retry com troca
de chave apenas no caminho normal; `DoStreamResponse` fazia uma única tentativa.
Resultado: 429 na primeira chave esgotada encerrava a requisição (com `auto`, o
failover mudava de modelo e às vezes caía numa chave boa; com modelo explícito,
morava no 429).

O patch repete **somente antes do primeiro byte** (status 429/erros de transporte
configurados). Depois que o stream começou, nunca repete — evita duplicar saída.
Não mexe em `RawBodyReader` (corpo não repetível).

Além disso, o OpenCode Zen responde **403** `"An active OpenCode Go subscription
is required..."` quando uma chave não tem assinatura para o modelo escolhido
(observado em `deepseek-v4.1-flash` via `auto`). Como 403 não estava na lista de
retry, a requisição morria sem tentar as outras chaves. O construtor
`opencodego.New` acrescenta 403 à política de retry **apenas deste provedor**
(ou seja, a rotação tenta a próxima credencial). Teste:
`internal/providers/opencodego/retry403_test.go`.

O alias `auto` é um virtual model com 4 targets na ordem
`hy4-flash, deepseek-v4.1-flash, muse-spark-1.3-contributor, mimo-v2.6-flash`
(pesos `10/3/2/1`). A estratégia **Failover** está ativa desde 2026-12-05: a
ordem declarada é a prioridade — `hy4-flash` é o principal e os seguintes só
entram se ele falhar. Pesos são ignorados nessa estratégia (eles só valem em
`round_robin`). Para **respeitar a fila**, use Failover; para distribuir carga
entre os modelos conforme os pesos, use Round-robin. Em nenhum caso um modelo
fica fixo: a lista inteira continua disponível como fallback.
Para não quebrar a sessão quando o modelo escolhido dá 403 de assinatura, a
frase `subscription is required` foi acrescentada aos erros de failover padrão
(`config/failover_policy.go`): o gateway tenta os outros alvos da lista, sem
fixar nenhum modelo. Teste:
`internal/gateway/failover_policy_test.go`.

---

## 8. Plugin `rsrouter-usage` no OpenCode

Arquivos locais (não dependem do container):

- `~/.config/opencode/plugins/rsrouter-usage/gui-experimental.cjs`
- `~/.config/opencode/plugins/rsrouter-usage/dist/gui-experimental.cjs` (hash idêntico)
- `~/.config/opencode/opencode.json` — provider `gomodel` com baseURL terminando em `/v1`

Comportamento:

- Busca o endpoint de cota a cada **60 s** (`B = 6e4`) via IPC `rsrouter-usage.fetch`.
- Renderiza `5h`, `Semana`, `Mês` como `<percent>%`, chips centralizados.
- Ícone `⟳` chama `rsrouter-usage.restart` (diálogo de confirmação) — implementado
  no `main` do plugin, não via `commands.run("service-restart.restart")` (falhava
  silenciosamente).

Se o widget não atualizar em até 60 s, recarregar o Desktop.

---

## 9. Operação rotineira

### Deploy

```powershell
$env:PHASE_SERVICE_TOKEN = $env:PHASE_TOKEN_CLI
$pt = phase.exe secrets get EASYPANEL_ROMECI_TOKEN_API `
        --app "Agentes de IA" --env Development | ConvertFrom-Json
$h = @{ Authorization = "Bearer $($pt.value)" }

Invoke-RestMethod -Uri 'https://docker.romeci.com.br/api/deployAppService' `
  -Headers $h -Method Post -ContentType 'application/json' `
  -Body '{"projectName":"ferramentas","serviceName":"gomodel","forceRebuild":true}' `
  -TimeoutSec 12
```

O POST costuma dar **timeout** mesmo quando o deploy foi iniciado — não repetir
logo em seguida. Confirmar com:

```powershell
$r = Invoke-RestMethod -Uri `
  'https://docker.romeci.com.br/api/inspectAppService?projectName=ferramentas&serviceName=gomodel' `
  -Headers $h -TimeoutSec 30
$r.commit.hash
```

### Validação pós-deploy

```bash
BASE=https://gomodel.romeci.com.br
curl -s -o /dev/null -w '%{http_code}\n' -A 'Mozilla/5.0' $BASE/health
curl -s -o /dev/null -w '%{http_code}\n' -A 'Mozilla/5.0' \
  -H "Authorization: Bearer <MASTER_KEY>" $BASE/admin/dashboard
curl -s -A 'Mozilla/5.0' -H "Authorization: Bearer <MASTER_KEY>" \
  $BASE/admin/provider-credentials/opencode-usage
```

Teste de streaming com modelo explícito (o caso que falhava):

```bash
curl -sS -A 'Mozilla/5.0' -H "Authorization: Bearer <MASTER_KEY>" \
  -H 'Content-Type: application/json' --data-binary @req.json \
  $BASE/v1/chat/completions
# req.json: {"model":"Opencode Go/hy4-flash","messages":[{"role":"user","content":"say ok"}],"stream":true,"max_tokens":8}
```

### Problemas comuns

| Sintoma | Causa | Ação |
|---|---|---|
| Widget mostra 100% numa conta esgotada | Endpoint antigo / ainda em `moreConsumed` | Conferir `commit.hash` = `0ddffb52`; novo fallback já evita isso |
| 429 com modelo explícito | Caminho de stream sem retry (pré-`f657d971`) | Confirmar deploy; 7 requisições seguidas devem dar 200 |
| Dashboard 404 | `dist` gitignored sem stage Node no Dockerfile | Confirmar commit `b06138b5` ou posterior |
| Widget não atualiza | Cache de 60 s | Esperar ou recarregar Desktop |
| Chaves somem após restart | Volume não montado | Verificar mount `gomodel_data` em `/app/data` |
| Cloudflare bloqueia 403 | UA padrão de Python/ferramenta | Usar UA de navegador/curl |

---

## 10. Pendências conhecidas

- [ ] Validar no Desktop o botão `⟳` (deve abrir "Reiniciar serviço do OpenCode").
- [ ] Trocar `PORT=8080` do serviço por uma porta alta aleatória (regra do usuário).
- [ ] Rotacionar as 2 chaves `oc_sk_...` que estão com `monthly=100%`.

---

## 11. Histórico

- 2026-12-05: correção do roteamento em stream (`f657d971`), dashboard no Docker
  (`b06138b5`), endpoint de cota (`4e7ef402`), rastreador da chave em uso
  (`0ddffb52`). Todos pushed em `rs/quota` e deployados em `ferramentas/gomodel`.
- 2026-12-05: retry de 403 de assinatura no provedor `opencode_go`, para o `auto`
  trocar de chave quando uma credencial não tem assinatura para o modelo.
- 2026-12-05: failover entre os modelos da lista do `auto` em 403 de assinatura
  (`subscription is required`), mantendo rodízio ponderado sem fixar modelo.
- 2026-12-05: estratégia do `auto` mudada para `failover` a pedido do usuário,
  para respeitar a ordem da lista; validado com 10× `auto` → 10× 200, todas
  resolvendo `hy4-flash`.
