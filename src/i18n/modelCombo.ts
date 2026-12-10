import { createBespokeI18n, type BespokeEntry } from './bespoke';

const messages = {
  title: ["模型组合", "Model combos", "モデルコンボ", "Комбинации моделей", "Combos de modelos"],
  description: ["一个名称对应多个候选模型，按策略逐个尝试，无需手动改 JSON。", "One name maps to multiple candidate models, tried in strategy order. No manual JSON edits.", "1つの名前で複数の候補モデルを戦略順に試行します。JSON の手動編集は不要です。", "Одно имя — несколько моделей-кандидатов, перебор по стратегии. Без ручного JSON.", "Um nome corresponde a vários modelos candidatos, tentados na ordem da estratégia. Sem editar JSON."],
  add: ["新建组合", "New combo", "新規コンボ", "Новая комбинация", "Novo combo"],
  empty: ["还没有组合，点击新建组合开始。", "No combos yet. Create one to start.", "コンボはまだありません。作成して開始してください。", "Комбинаций пока нет. Создайте первую.", "Ainda não há combos. Crie um para começar."],
  comboName: ["组合名称", "Combo name", "コンボ名", "Имя комбинации", "Nome do combo"],
  comboNamePlaceholder: ["如 premium-coding", "e.g. premium-coding", "例: premium-coding", "например premium-coding", "ex.: premium-coding"],
  strategy: ["策略", "Strategy", "方式", "Стратегия", "Estratégia"],
  strategyFallback: ["故障转移", "Fallback", "フォールバック", "Резервный переход", "Contingência"],
  strategyFallbackHint: ["按顺序尝试，失败时自动换下一个。", "Try in order; move to the next one on failure.", "順番に試し、失敗時は次へ。", "По порядку; при сбое — к следующей.", "Tenta em ordem; passa para o próximo em caso de falha."],
  strategyRoundRobin: ["轮询", "Round robin", "ラウンドロビン", "По кругу", "Revezamento"],
  strategyRoundRobinHint: ["按请求轮换，应对配额更平滑。", "Rotate across requests for smoother quota usage.", "リクエストごとに切替、クォータ消費を平滑化。", "Чередование запросов для ровного расхода квоты.", "Alterna entre solicitações para um uso de cota mais uniforme."],
  stickyLimit: ["轮换步长", "Sticky limit", "切替間隔", "Шаг чередования", "Intervalo de revezamento"],
  stickyLimitHint: ["每个模型连续承接请求数后轮换。", "Requests served per model before rotating.", "切替前に各モデルが処理する件数。", "Запросов на модель перед переходом.", "Solicitações atendidas por modelo antes de alternar."],
  candidates: ["候选模型", "Candidate models", "候補モデル", "Модели-кандидаты", "Modelos candidatos"],
  candidateEmpty: ["拖入右侧模型，或点击添加。", "Drag models from the right, or add one.", "右からドラッグ、または追加。", "Перетащите модели справа или добавьте.", "Arraste modelos da direita ou adicione um."],
  orderHint: ["拖动排序：越靠前越先尝试。", "Drag to reorder: earlier means tried first.", "ドラッグで並替：上ほど先に試行。", "Порядок drag-and-drop: выше — раньше.", "Arraste para reordenar: quanto mais acima, antes é tentado."],
  fallbackBadge: ["首选", "First", "優先", "Первая", "Primeiro"],
  addModel: ["添加模型", "Add model", "モデル追加", "Добавить модель", "Adicionar modelo"],
  remove: ["移除", "Remove", "削除", "Убрать", "Remover"],
  removeCombo: ["删除组合", "Delete combo", "コンボ削除", "Удалить комбинацию", "Excluir combo"],
  confirmDelete: ["确认删除", "Confirm delete", "削除を確定", "Подтвердить удаление", "Confirmar exclusão"],
  cancelDelete: ["取消", "Cancel", "キャンセル", "Отмена", "Cancelar"],
  removeComboConfirm: ["确定删除组合“{name}”吗？", "Delete combo “{name}”?", "コンボ「{name}」を削除しますか？", "Удалить комбинацию «{name}»?", "Excluir o combo “{name}”?"],
  available: ["可用模型", "Available models", "利用可能なモデル", "Доступные модели", "Modelos disponíveis"],
  availableHint: ["来自已配置的供应商与凭据目录。", "From configured providers and credential catalogs.", "設定済みプロバイダーと認証情報から。", "Из настроенных провайдеров и каталогов.", "De provedores configurados e catálogos de credenciais."],
  search: ["搜索模型…", "Search models…", "モデル検索…", "Поиск моделей…", "Buscar modelos…"],
  credentialModels: ["凭据目录", "Credential catalogs", "認証情報", "Каталоги учетных данных", "Catálogos de credenciais"],
  loadingModels: ["正在读取模型…", "Loading models…", "モデル読込中…", "Загрузка моделей…", "Carregando modelos…"],
  nameError: ["名称需为 1–128 字符，不能是 auto，不能重复。", "Name must be 1–128 chars, not auto, and unique.", "名前は1–128文字、auto 不可、重複不可。", "Имя: 1–128 символов, не auto, уникально.", "O nome deve ter 1–128 caracteres, não pode ser auto nem se repetir."],
  emptyError: ["每个组合至少需要 1 个候选模型。", "Each combo needs at least one candidate model.", "各コンボに1件以上の候補が必要です。", "Каждой комбинации нужна хотя бы одна модель.", "Cada combo precisa de ao menos um modelo candidato."],
  duplicateTarget: ["候选模型重复。", "Duplicate candidate model.", "候補が重複しています。", "Модель-кандидат повторяется.", "Modelo candidato duplicado."],
  recursive: ["候选不能与组合同名。", "A candidate must not equal the combo name.", "候補はコンボ名と同じにできません。", "Кандидат не должен совпадать с именем.", "Um candidato não pode ter o nome do combo."],
  usage: ["客户端填写模型名称为此组合名即可。", "Clients just set the model field to this combo name.", "クライアントはモデル名にこの名前を指定。", "Клиенты указывают это имя в поле модели.", "Os clientes usam este nome no campo de modelo."],
} as const satisfies Record<string, BespokeEntry>;

export type ModelComboMessage = keyof typeof messages;
const { ptBR, text } = createBespokeI18n(messages);
export const modelComboPtBR = ptBR;
export const modelComboText = text;
