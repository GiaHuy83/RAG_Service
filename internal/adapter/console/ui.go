package console

const consoleHTML = `<!DOCTYPE html>
<html lang="vi">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>RAG Service Console</title>
  <style>
    :root {
      --bg: #0b0f19; --surface: #121826; --surface-2: #1a2235;
      --border: #263149; --text: #e6edf7; --muted: #8b9bb4;
      --accent: #3b82f6; --accent-hover: #2563eb; --green: #10b981;
      --amber: #f59e0b; --red: #ef4444;
    }
    * { box-sizing: border-box; margin: 0; padding: 0; }
    body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Inter, sans-serif; background: var(--bg); color: var(--text); line-height: 1.5; min-height: 100vh; }
    .hidden { display: none !important; }
    button { cursor: pointer; border: none; border-radius: 8px; font-weight: 600; font-size: 13px; padding: 8px 14px; transition: background 0.15s; }
    .btn-primary { background: var(--accent); color: #fff; }
    .btn-primary:hover { background: var(--accent-hover); }
    .btn-secondary { background: var(--surface-2); color: var(--text); border: 1px solid var(--border); }
    .btn-danger { background: rgba(239,68,68,0.15); color: #fca5a5; border: 1px solid rgba(239,68,68,0.35); }
    .btn-sm { padding: 5px 10px; font-size: 12px; }
    input, select, textarea { width: 100%; background: #0d1320; color: var(--text); border: 1px solid var(--border); border-radius: 8px; padding: 9px 12px; font-size: 13px; outline: none; }
    textarea { min-height: 120px; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; }
    input:focus, select:focus, textarea:focus { border-color: var(--accent); }

    #login-screen { display: flex; align-items: center; justify-content: center; min-height: 100vh; padding: 20px; }
    .login-card { width: 100%; max-width: 420px; background: var(--surface); border: 1px solid var(--border); border-radius: 14px; padding: 32px; box-shadow: 0 20px 50px rgba(0,0,0,0.4); }
    .login-card h1 { font-size: 20px; margin-bottom: 6px; }
    .login-card p { color: var(--muted); font-size: 13px; margin-bottom: 20px; }
    .form-group { margin-bottom: 13px; }
    .form-group label { display: block; font-size: 12px; color: var(--muted); margin-bottom: 5px; font-weight: 500; }

    header { background: var(--surface); border-bottom: 1px solid var(--border); padding: 14px 24px; display: flex; align-items: center; justify-content: space-between; gap: 16px; flex-wrap: wrap; }
    .brand { display: flex; align-items: center; gap: 10px; font-weight: 700; font-size: 16px; }
    .brand-dot { width: 10px; height: 10px; border-radius: 50%; background: var(--green); box-shadow: 0 0 10px var(--green); }
    .nav-tabs { display: flex; gap: 8px; flex-wrap: wrap; }
    .nav-tab { background: transparent; color: var(--muted); padding: 8px 14px; border-radius: 8px; }
    .nav-tab.active { background: var(--surface-2); color: var(--text); border: 1px solid var(--border); }
    main { max-width: 1280px; margin: 0 auto; padding: 24px; }

    .kpi-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(190px, 1fr)); gap: 14px; margin-bottom: 22px; }
    .kpi-card { background: var(--surface); border: 1px solid var(--border); border-radius: 12px; padding: 16px 18px; }
    .kpi-label { font-size: 12px; color: var(--muted); margin-bottom: 6px; }
    .kpi-val { font-size: 24px; font-weight: 700; }

    .panel { background: var(--surface); border: 1px solid var(--border); border-radius: 12px; padding: 18px; margin-bottom: 20px; }
    .toolbar { display: flex; gap: 10px; flex-wrap: wrap; align-items: center; justify-content: space-between; margin-bottom: 16px; }
    .row-2 { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }

    table { width: 100%; border-collapse: collapse; font-size: 13px; }
    th, td { text-align: left; padding: 11px 12px; border-bottom: 1px solid var(--border); }
    th { color: var(--muted); font-weight: 600; font-size: 12px; text-transform: uppercase; }
    .mono { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 12px; }
    .badge { display: inline-block; padding: 3px 8px; border-radius: 999px; font-size: 11px; font-weight: 700; background: rgba(16,185,129,0.16); color: #34d399; }

    .provider-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(340px, 1fr)); gap: 18px; }
    .provider-card { background: var(--surface); border: 1px solid var(--border); border-radius: 12px; padding: 20px; }
    .provider-head { display: flex; align-items: center; justify-content: space-between; margin-bottom: 12px; }
    .toggle-row { display: flex; align-items: center; gap: 8px; font-size: 13px; margin-bottom: 8px; }
    .toggle-row input[type=checkbox] { width: 16px; height: 16px; }

    .chat-box { background: #0d1320; border: 1px solid var(--border); border-radius: 10px; padding: 16px; min-height: 220px; max-height: 460px; overflow-y: auto; margin-bottom: 14px; }
    .msg { margin-bottom: 14px; padding: 12px 14px; border-radius: 10px; font-size: 13.5px; white-space: pre-wrap; }
    .msg-user { background: rgba(59,130,246,0.18); border: 1px solid rgba(59,130,246,0.35); }
    .msg-ai { background: var(--surface-2); border: 1px solid var(--border); }
    .citation-card { background: #0d1320; border: 1px solid var(--border); border-radius: 8px; padding: 10px 12px; margin-top: 8px; font-size: 12px; }

    .modal-backdrop { position: fixed; inset: 0; background: rgba(0,0,0,0.65); display: flex; align-items: center; justify-content: center; padding: 20px; z-index: 50; }
    .modal { width: 100%; max-width: 720px; max-height: 90vh; overflow-y: auto; background: var(--surface); border: 1px solid var(--border); border-radius: 14px; padding: 22px; }
    .modal-head { display: flex; justify-content: space-between; align-items: center; margin-bottom: 16px; }
    pre { background: #0d1320; border: 1px solid var(--border); border-radius: 8px; padding: 12px; overflow-x: auto; font-size: 12px; color: #cbd5e1; white-space: pre-wrap; }
    .toast { position: fixed; right: 20px; bottom: 20px; background: var(--surface-2); border: 1px solid var(--border); color: var(--text); padding: 11px 16px; border-radius: 10px; font-size: 13px; z-index: 100; }
  </style>
</head>
<body>
  <div id="login-screen">
    <div class="login-card">
      <h1>RAG Service Console</h1>
      <p>Đăng nhập bằng <code>X-API-Key</code> để nạp tài liệu (Chunking + pgvector Embedding), cấu hình AI Key (Gemini / OpenAI / Claude) và hỏi đáp RAG.</p>
      <div class="form-group">
        <label>API Key (API_KEYS)</label>
        <input id="login-key" type="password" placeholder="Nhập API key..." />
      </div>
      <div id="login-err" style="color:#f87171;font-size:12px;margin-bottom:10px;" class="hidden"></div>
      <button class="btn-primary" style="width:100%" onclick="login()">Đăng nhập Console</button>
    </div>
  </div>

  <div id="app-shell" class="hidden">
    <header>
      <div class="brand">
        <span class="brand-dot"></span>
        <span>RAG Service Console</span>
        <span id="schema-badge" class="badge">schema: rag (pgvector)</span>
      </div>
      <div class="nav-tabs">
        <button class="nav-tab active" data-tab="chat" onclick="switchTab('chat')">RAG Playground</button>
        <button class="nav-tab" data-tab="toc" onclick="switchTab('toc')">Mục lục Tri thức (Tree TOC)</button>
        <button class="nav-tab" data-tab="docs" onclick="switchTab('docs')">Tài liệu &amp; Chunks</button>
        <button class="nav-tab" data-tab="rbac" onclick="switchTab('rbac')">Phân quyền Role (RBAC)</button>
        <button class="nav-tab" data-tab="providers" onclick="switchTab('providers')">Cổng nhập Key AI</button>
        <button class="nav-tab" data-tab="mcp" onclick="switchTab('mcp')">MCP &amp; Tích hợp</button>
      </div>
      <button class="btn-secondary btn-sm" onclick="logout()">Đăng xuất</button>
    </header>

    <main>
      <div class="kpi-grid">
        <div class="kpi-card"><div class="kpi-label">Tài liệu đã nạp</div><div class="kpi-val" id="kpi-docs">0</div></div>
        <div class="kpi-card"><div class="kpi-label">Tổng Chunks</div><div class="kpi-val" style="color:var(--accent)" id="kpi-chunks">0</div></div>
        <div class="kpi-card"><div class="kpi-label">Chunks có Vector (768d)</div><div class="kpi-val" style="color:var(--green)" id="kpi-emb">0</div></div>
        <div class="kpi-card"><div class="kpi-label">Chat / Embed mặc định</div><div class="kpi-val" style="font-size:15px" id="kpi-defs">—</div></div>
      </div>

      <!-- TAB 1: RAG Playground -->
      <section id="tab-chat">
        <div class="panel">
          <div class="toolbar">
            <div style="display:flex;gap:10px;flex-wrap:wrap;flex:1">
              <select id="q-provider" style="max-width:200px">
                <option value="">AI mặc định</option>
                <option value="gemini">Google Gemini</option>
                <option value="openai">OpenAI</option>
                <option value="claude">Anthropic Claude</option>
                <option value="openai_compat">OpenAI-Compatible</option>
              </select>
              <select id="q-strategy" style="max-width:210px" title="Chiến lược truy xuất">
                <option value="tree_index">Tree Index (Entry-Point TOC)</option>
                <option value="hybrid">Hybrid (pgvector + FTS)</option>
                <option value="auto">Auto (Thông minh)</option>
              </select>
              <select id="q-web-mode" style="max-width:205px" title="Chế độ duyệt Web">
                <option value="off">Web: Tắt (Chỉ nội bộ)</option>
                <option value="fallback">Web: Dự phòng khi thiếu KB</option>
                <option value="always">Web: Kết hợp song song</option>
              </select>
              <input id="q-roles" placeholder="Role giả lập (vd: customer,admin)" style="max-width:190px" title="Để trống = mặc định; nhập role để test RBAC Scope" />
              <input id="q-namespace" value="default" placeholder="Namespace" style="max-width:130px" />
              <input id="q-topk" type="number" value="5" min="1" max="20" style="max-width:80px" title="Top-K chunks" />
            </div>
            <button class="btn-secondary btn-sm" onclick="clearChat()">Xóa hội thoại</button>
          </div>

          <div id="chat-box" class="chat-box">
            <div style="color:var(--muted);font-size:13px;">Nhập câu hỏi bên dưới để hệ thống thực hiện <strong>Hybrid Retrieval (pgvector Cosine + Full-Text RRF)</strong> và trả lời kèm trích dẫn [1], [2]...</div>
          </div>

          <div style="display:flex;gap:10px">
            <input id="q-input" placeholder="Hỏi bất cứ điều gì về tài liệu đã nạp..." onkeydown="if(event.key==='Enter') runQuery()" />
            <button class="btn-primary" onclick="runQuery()" id="btn-ask">Hỏi RAG</button>
          </div>
        </div>
      </section>

      <!-- TAB 1B: Hierarchical Tree TOC Browser -->
      <section id="tab-toc" class="hidden">
        <div class="panel">
          <div class="toolbar">
            <div>
              <h3>Mục lục Tri thức Phân tầng (Entry-Point B-Tree TOC)</h3>
              <div id="toc-breadcrumb" style="font-size:12px;color:var(--muted);margin-top:4px;">/</div>
            </div>
            <div style="display:flex;gap:8px;flex-wrap:wrap">
              <input id="toc-ns" value="default" placeholder="Namespace" style="max-width:130px" />
              <input id="toc-search" placeholder="Tìm nhanh trong Index (tiêu đề, mục lục)..." style="max-width:260px" onkeydown="if(event.key==='Enter') searchTOCIndex()" />
              <button class="btn-secondary btn-sm" onclick="searchTOCIndex()">Tìm Index</button>
              <button class="btn-primary btn-sm" onclick="loadTOC('')">Về Root /</button>
            </div>
          </div>

          <div id="toc-branches" style="display:flex;gap:10px;flex-wrap:wrap;margin-bottom:16px;"></div>
          <div id="toc-docs" style="margin-bottom:16px;"></div>
          <details>
            <summary style="cursor:pointer;color:var(--accent);font-size:12px;margin-bottom:8px;">Xem Entry-Point TOC Markdown (dữ liệu AI Agent đọc)</summary>
            <pre id="toc-markdown"></pre>
          </details>
        </div>
      </section>

      <!-- TAB 2: Documents & Chunks -->
      <section id="tab-docs" class="hidden">
        <div class="panel">
          <div class="toolbar">
            <h3>Kho Tài liệu (Heading-Aware Recursive Chunking + pgvector)</h3>
            <div style="display:flex;gap:8px">
              <button class="btn-secondary" onclick="loadDocs()">Làm mới</button>
              <button class="btn-primary" onclick="openIngestModal()">+ Nạp tài liệu mới</button>
            </div>
          </div>
          <div style="overflow-x:auto">
            <table>
              <thead>
                <tr><th>ID</th><th>Tiêu đề</th><th>Namespace</th><th>Quyền (Roles)</th><th>Chunks (Size/Overlap)</th><th>Embed AI</th><th>Thao tác</th></tr>
              </thead>
              <tbody id="docs-tbody">
                <tr><td colspan="7" style="text-align:center;color:var(--muted)">Chưa có tài liệu nào.</td></tr>
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <!-- TAB 2B: RBAC Role Policies & Scope Token -->
      <section id="tab-rbac" class="hidden">
        <div class="panel">
          <h3 style="margin-bottom:8px;">Chính sách Phân quyền theo Role (RBAC Guardrails)</h3>
          <p style="font-size:12.5px;color:var(--muted);margin-bottom:14px;">Giới hạn nhánh mục lục (<code>category_path</code>), quyền duyệt Web và trần token cho từng vai trò người dùng. Tài liệu gắn <code>allowed_roles</code> riêng sẽ chỉ hiển thị cho đúng role được phép.</p>
          <div class="row-2">
            <div class="form-group"><label>Namespace</label><input id="rbac-ns" value="default" /></div>
            <div class="form-group"><label>Role (vd: guest, customer, staff, finance, admin)</label><input id="rbac-role" placeholder="customer" /></div>
          </div>
          <div class="row-2">
            <div class="form-group"><label>Allowed Category Prefixes (phân cách dấu phẩy, * = tất cả)</label><input id="rbac-allow" value="*" placeholder="faq, commerce/products" /></div>
            <div class="form-group"><label>Denied Category Prefixes (từ chối tuyệt đối)</label><input id="rbac-deny" placeholder="finance, hr, code" /></div>
          </div>
          <div class="row-2" style="align-items:center">
            <div class="form-group"><label>Max Context Tokens (0 = dùng mặc định 2200)</label><input id="rbac-maxtok" type="number" value="0" min="0" /></div>
            <label class="toggle-row" style="margin-top:10px;"><input id="rbac-web" type="checkbox" checked /> <span>Cho phép Role này dùng Web Search Toggle</span></label>
          </div>
          <button class="btn-primary" onclick="saveRolePolicy()">Lưu Chính sách Role</button>
        </div>

        <div class="panel">
          <div class="toolbar">
            <h3>Danh sách Role Policies</h3>
            <button class="btn-secondary btn-sm" onclick="loadRolePolicies()">Làm mới</button>
          </div>
          <div style="overflow-x:auto">
            <table>
              <thead><tr><th>Namespace</th><th>Role</th><th>Allowed Prefixes</th><th>Denied Prefixes</th><th>Web</th><th>Thao tác</th></tr></thead>
              <tbody id="rbac-tbody"><tr><td colspan="6" style="text-align:center;color:var(--muted)">Chưa có policy nào.</td></tr></tbody>
            </table>
          </div>
        </div>

        <div class="panel">
          <h3 style="margin-bottom:8px;">Cấp Signed Scope Token (<code>rscope_...</code>) cho Frontend</h3>
          <p style="font-size:12.5px;color:var(--muted);margin-bottom:12px;">Tạo token đã ký HMAC-SHA256 để gắn vào ứng dụng web/mobile. Người dùng cuối không thể tự sửa JSON để giả mạo quyền <code>admin</code>.</p>
          <div class="row-2">
            <div class="form-group"><label>Namespace</label><input id="tok-ns" value="default" /></div>
            <div class="form-group"><label>Roles (phân cách dấu phẩy)</label><input id="tok-roles" value="customer" /></div>
          </div>
          <div style="display:flex;gap:10px;align-items:center;flex-wrap:wrap">
            <button class="btn-primary" onclick="mintScopeToken()">Tạo Scope Token</button>
            <input id="tok-out" readonly placeholder="Token rscope_... sẽ hiện ở đây" style="flex:1;min-width:240px" class="mono" />
          </div>
        </div>
      </section>

      <!-- TAB 3: AI Providers -->
      <section id="tab-providers" class="hidden">
        <div style="margin-bottom:16px;color:var(--muted);font-size:13px;">
          Nhập API Key cho <strong>Google Gemini</strong>, <strong>OpenAI</strong>, <strong>Anthropic Claude</strong>, hoặc <strong>OpenAI-Compatible</strong> (OpenRouter, Groq, DeepSeek, Ollama). Chọn AI mặc định cho <strong>Chat</strong> và <strong>Embedding (768-dim pgvector)</strong> rồi bấm Lưu để <strong>hot-reload ngay lập tức</strong>.
        </div>
        <div id="provider-grid" class="provider-grid"></div>
      </section>

      <!-- TAB 4: MCP -->
      <section id="tab-mcp" class="hidden">
        <div class="panel">
          <h3 style="margin-bottom:10px;">Kết nối AI Agent qua Streamable HTTP MCP</h3>
          <pre id="mcp-snippet"></pre>
        </div>
        <div class="panel">
          <h3 style="margin-bottom:10px;">Ví dụ gọi API Nạp tài liệu &amp; Hỏi RAG</h3>
          <pre id="curl-snippet"></pre>
        </div>
      </section>
    </main>
  </div>

  <!-- Ingest Modal -->
  <div id="ingest-modal" class="modal-backdrop hidden">
    <div class="modal">
      <div class="modal-head">
        <h3>Nạp tài liệu vào Knowledge Base</h3>
        <button class="btn-secondary btn-sm" onclick="closeModal('ingest-modal')">Đóng</button>
      </div>
      <div class="form-group">
        <label>Tải file từ máy (.pdf, .png, .jpg, .webp, .md, .txt, .csv, .json)</label>
        <input id="in-file" type="file" accept=".pdf,.png,.jpg,.jpeg,.webp,.md,.txt,.csv,.json" onchange="readFileIntoForm(event)" />
      </div>
      <div id="ocr-box" class="hidden" style="background:#0d1320;border:1px solid var(--border);border-radius:10px;padding:12px;margin-bottom:13px;">
        <div class="row-2">
          <div class="form-group" style="margin-bottom:8px;">
            <label>Chế độ đọc PDF / Ảnh (2-Tier OCR)</label>
            <select id="in-ocrmode">
              <option value="auto">Tự động (Bóc text PDF gốc 0đ, scan/ảnh dùng Vision OCR)</option>
              <option value="force_ocr">Bắt buộc Vision AI OCR (Chuẩn bảng &amp; # Heading)</option>
              <option value="native_only">Chỉ bóc text PDF gốc (Không gọi AI OCR)</option>
            </select>
          </div>
          <div class="form-group" style="margin-bottom:8px;">
            <label>AI Provider cho Vision OCR</label>
            <select id="in-ocrprov">
              <option value="">Mặc định (Ưu tiên Gemini Flash)</option>
              <option value="gemini">Google Gemini</option>
              <option value="openai">OpenAI Vision</option>
              <option value="claude">Anthropic Claude</option>
              <option value="openai_compat">OpenAI-Compatible</option>
            </select>
          </div>
        </div>
        <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;">
          <span id="ocr-status" style="font-size:12px;color:var(--muted);">Có thể bấm xem trước OCR hoặc bấm thẳng nút Nạp bên dưới.</span>
          <button type="button" class="btn-secondary btn-sm" id="btn-ocr-preview" onclick="previewFileOCR()">Xem trước OCR / Bóc chữ sang Markdown</button>
        </div>
      </div>
      <div class="row-2">
        <div class="form-group"><label>Tiêu đề tài liệu</label><input id="in-title" placeholder="Chính sách đổi trả 2026" /></div>
        <div class="form-group"><label>Namespace</label><input id="in-ns" value="default" /></div>
      </div>
      <div class="row-2">
        <div class="form-group"><label>Category Path (vd: commerce/payments/refunds)</label><input id="in-cat" placeholder="general" /></div>
        <div class="form-group"><label>Cross Paths (phân cách dấu phẩy, tuỳ chọn)</label><input id="in-cross" placeholder="commerce/orders, policies/finance" /></div>
      </div>
      <div class="form-group">
        <label>Tóm tắt 1 dòng (Summary — để trống nếu muốn AI/hệ thống tự tạo)</label>
        <input id="in-summary" placeholder="Quy định hoàn tiền đơn hàng qua PayOS trong 30 ngày..." />
      </div>
      <div class="row-2">
        <div class="form-group">
          <label>Quyền truy cập tài liệu (Allowed Roles — Chọn nhanh hoặc nhập tay)</label>
          <div id="in-role-chips" style="display:flex;gap:6px;flex-wrap:wrap;margin-bottom:6px;"></div>
          <input id="in-roles" value="*" placeholder="*, admin, finance, staff" />
        </div>
        <div class="form-group"><label>Source / Đường dẫn File (cho Upsert)</label><input id="in-source" placeholder="vd: policies/refund.md hoặc src/auth.go" /></div>
      </div>
      <label class="toggle-row" style="margin-bottom:8px;"><input id="in-autoclassify" type="checkbox" checked /> <span>Tự động phân loại Category Path &amp; Summary bằng AI khi nạp</span></label>
      <label class="toggle-row" style="margin-bottom:12px;"><input id="in-upsert" type="checkbox" /> <span>Upsert theo Source (Bỏ qua OCR/Embed nếu file không đổi)</span></label>
      <div class="row-2">
        <div class="form-group"><label>Chunk Size (800 – 1200 ký tự)</label><input id="in-size" type="number" min="800" max="1200" step="50" value="800" /></div>
        <div class="form-group"><label>Chunk Overlap (0 – 300 ký tự)</label><input id="in-overlap" type="number" min="0" max="300" step="10" value="150" /></div>
      </div>
      <div class="form-group">
        <label>Hoặc nạp trực tiếp từ File Service (<code>file_id</code> — đã upload lên R2/Supabase Storage)</label>
        <input id="in-fileid" placeholder="vd: file_abc123... (để trống nếu upload từ máy hoặc dán text)" />
      </div>
      <div class="form-group">
        <label>Nội dung tài liệu (hỗ trợ Markdown # heading để chunk giữ ngữ cảnh)</label>
        <textarea id="in-content" placeholder="# Chương 1: Quy định chung&#10;Nội dung tài liệu..."></textarea>
      </div>
      <button class="btn-primary" style="width:100%" id="btn-ingest" onclick="submitIngest()">Chunking + Embedding &amp; Lưu vào Supabase</button>
    </div>
  </div>

  <!-- Document Permissions Modal -->
  <div id="perm-modal" class="modal-backdrop hidden">
    <div class="modal" style="max-width:520px">
      <div class="modal-head">
        <h3 id="perm-title">Phân quyền Tài liệu</h3>
        <button class="btn-secondary btn-sm" onclick="closeModal('perm-modal')">Đóng</button>
      </div>
      <input type="hidden" id="perm-doc-id" />
      <p style="font-size:12.5px;color:var(--muted);margin-bottom:12px;">Chọn những vai trò được phép tìm kiếm &amp; hỏi đáp trên tài liệu này (cập nhật tức thì, không cần chạy lại Embedding).</p>
      <div class="form-group">
        <label>Chọn nhanh Role</label>
        <div id="perm-role-chips" style="display:flex;gap:6px;flex-wrap:wrap;margin-bottom:8px;"></div>
        <input id="perm-roles" placeholder="*, admin, finance, staff" />
      </div>
      <div class="form-group">
        <label>Category Path (tuỳ chọn)</label>
        <input id="perm-cat" placeholder="policies/finance" />
      </div>
      <button class="btn-primary" style="width:100%" onclick="saveDocPermissions()">Lưu Quyền Truy cập</button>
    </div>
  </div>

  <!-- Chunks Inspector Modal -->
  <div id="chunks-modal" class="modal-backdrop hidden">
    <div class="modal">
      <div class="modal-head">
        <h3 id="chunks-title">Danh sách Chunks</h3>
        <button class="btn-secondary btn-sm" onclick="closeModal('chunks-modal')">Đóng</button>
      </div>
      <div id="chunks-list"></div>
    </div>
  </div>

  <div id="toast" class="toast hidden"></div>

  <script>
    const PROVIDER_META = {
      gemini: {
        title: "Google Gemini (Chat + 768d Embed)",
        supportsEmbed: true,
        fields: [
          { key: "api_key", label: "Gemini API Key (AIza...)", secret: true },
          { key: "chat_model", label: "Chat Model (vd: gemini-3.5-flash-lite)", secret: false },
          { key: "embed_model", label: "Embed Model (vd: gemini-embedding-001)", secret: false },
          { key: "base_url", label: "Base URL", secret: false }
        ]
      },
      openai: {
        title: "OpenAI (Chat + 768d Embed)",
        supportsEmbed: true,
        fields: [
          { key: "api_key", label: "OpenAI API Key (sk-...)", secret: true },
          { key: "chat_model", label: "Chat Model (vd: gpt-4o-mini)", secret: false },
          { key: "embed_model", label: "Embed Model (text-embedding-3-small)", secret: false },
          { key: "base_url", label: "Base URL", secret: false }
        ]
      },
      claude: {
        title: "Anthropic Claude (Chat)",
        supportsEmbed: false,
        fields: [
          { key: "api_key", label: "Anthropic API Key (sk-ant-...)", secret: true },
          { key: "chat_model", label: "Chat Model (vd: claude-3-5-sonnet-latest)", secret: false },
          { key: "base_url", label: "Base URL", secret: false }
        ]
      },
      openai_compat: {
        title: "OpenAI-Compatible (OpenRouter / Groq / Ollama)",
        supportsEmbed: true,
        fields: [
          { key: "base_url", label: "Base URL (vd: https://openrouter.ai/api/v1)", secret: false },
          { key: "api_key", label: "API Key", secret: true },
          { key: "chat_model", label: "Chat Model", secret: false },
          { key: "embed_model", label: "Embed Model (tuỳ chọn)", secret: false }
        ]
      },
      web_search: {
        title: "Web Search Toggle (Tavily / Brave / DuckDuckGo)",
        supportsEmbed: false,
        fields: [
          { key: "engine", label: "Engine (ddg | tavily | brave | native)", secret: false },
          { key: "api_key", label: "Tavily / Brave API Key (để trống nếu dùng DDG/Native)", secret: true }
        ]
      },
      classifier: {
        title: "External System-1 Classifier (Laya Sidecar)",
        supportsEmbed: false,
        fields: [
          { key: "base_url", label: "Laya Base URL (vd: http://laya:8099)", secret: false },
          { key: "api_key", label: "Classifier API Key (tuỳ chọn)", secret: true }
        ]
      },
      file_service: {
        title: "File Service Storage (qua API Gateway)",
        supportsEmbed: false,
        fields: [
          { key: "api_gateway_base_url", label: "API Gateway URL (vd: https://core-platform-8zlf.onrender.com)", secret: false },
          { key: "path_prefix", label: "File Service Path Prefix", secret: false },
          { key: "api_key", label: "File Service X-API-Key", secret: true }
        ]
      }
    };

    let apiKey = sessionStorage.getItem("rag_api_key") || "";
    let overviewData = null;
    let docsById = {};

    function toast(msg) {
      const el = document.getElementById("toast");
      el.textContent = msg;
      el.classList.remove("hidden");
      setTimeout(() => el.classList.add("hidden"), 3500);
    }

    async function apiFetch(url, opts = {}) {
      const baseHeaders = { "X-API-Key": apiKey };
      if (!opts.skipAdminBypass) baseHeaders["X-RAG-Admin"] = "true";
      const headers = Object.assign(baseHeaders, opts.headers || {});
      const res = await fetch(url, Object.assign({}, opts, { headers }));
      const data = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(data.error?.message || data.error || ("HTTP " + res.status));
      return data;
    }

    const PRESET_ROLES = ["*", "guest", "customer", "member", "staff", "support", "finance", "hr", "manager", "admin"];

    function renderRoleChips(containerId, inputId) {
      const container = document.getElementById(containerId);
      const input = document.getElementById(inputId);
      if (!container || !input) return;
      const cur = (input.value || "*").split(",").map(s => s.trim().toLowerCase()).filter(Boolean);
      container.innerHTML = PRESET_ROLES.map(r => {
        const active = cur.includes(r);
        const label = r === "*" ? "🌐 Công khai (*)" : ("🔒 " + r);
        const style = active
          ? "background:var(--accent);color:#fff;border:1px solid var(--accent);"
          : "background:#0d1320;color:var(--muted);border:1px solid var(--border);";
        return '<button type="button" class="btn-sm" style="' + style + '" onclick="toggleRoleChip(\'' + containerId + '\',\'' + inputId + '\',\'' + r + '\')">' + label + '</button>';
      }).join("");
    }

    function toggleRoleChip(containerId, inputId, role) {
      const input = document.getElementById(inputId);
      if (role === "*") {
        input.value = "*";
      } else {
        let cur = (input.value || "").split(",").map(s => s.trim().toLowerCase()).filter(s => s && s !== "*");
        if (cur.includes(role)) cur = cur.filter(x => x !== role);
        else cur.push(role);
        input.value = cur.length ? cur.join(", ") : "*";
      }
      renderRoleChips(containerId, inputId);
    }

    async function login() {
      const key = document.getElementById("login-key").value.trim();
      const errEl = document.getElementById("login-err");
      errEl.classList.add("hidden");
      if (!key) { errEl.textContent = "Vui lòng nhập API Key"; errEl.classList.remove("hidden"); return; }
      apiKey = key;
      try {
        await loadOverview();
        sessionStorage.setItem("rag_api_key", apiKey);
        document.getElementById("login-screen").classList.add("hidden");
        document.getElementById("app-shell").classList.remove("hidden");
        loadDocs(); loadProviders();
      } catch (e) {
        apiKey = "";
        errEl.textContent = "Đăng nhập thất bại: " + e.message;
        errEl.classList.remove("hidden");
      }
    }

    function logout() { sessionStorage.removeItem("rag_api_key"); location.reload(); }

    function switchTab(name) {
      ["chat", "toc", "docs", "rbac", "providers", "mcp"].forEach(t => {
        document.getElementById("tab-" + t).classList.toggle("hidden", t !== name);
      });
      document.querySelectorAll(".nav-tab").forEach(btn => btn.classList.toggle("active", btn.dataset.tab === name));
      if (name === "toc") loadTOC("");
      if (name === "docs") loadDocs();
      if (name === "rbac") loadRolePolicies();
      if (name === "providers") loadProviders();
      if (name === "mcp") renderMCPSnippets();
    }

    async function loadOverview() {
      overviewData = await apiFetch("/console/api/overview");
      const st = overviewData.stats || {};
      document.getElementById("kpi-docs").textContent = st.document_count || 0;
      document.getElementById("kpi-chunks").textContent = st.chunk_count || 0;
      document.getElementById("kpi-emb").textContent = st.embedded_chunks || 0;
      document.getElementById("kpi-defs").textContent = (overviewData.default_chat || "chưa bật") + " / " + (overviewData.default_embed || "FTS");
      renderMCPSnippets();
    }

    function clearChat() {
      document.getElementById("chat-box").innerHTML = '<div style="color:var(--muted);font-size:13px;">Hội thoại đã được làm mới.</div>';
    }

    async function runQuery() {
      const q = document.getElementById("q-input").value.trim();
      if (!q) return;
      const box = document.getElementById("chat-box");
      box.innerHTML += '<div class="msg msg-user"><strong>Bạn:</strong> ' + escapeHTML(q) + '</div>';
      document.getElementById("q-input").value = "";
      const btn = document.getElementById("btn-ask");
      btn.disabled = true; btn.textContent = "Đang truy xuất...";
      try {
        const rawRoles = document.getElementById("q-roles").value.trim();
        const callerRoles = rawRoles ? rawRoles.split(",").map(s => s.trim()).filter(Boolean) : [];
        const res = await apiFetch("/api/v1/rag/query", {
          method: "POST",
          skipAdminBypass: callerRoles.length > 0,
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            query: q,
            provider: document.getElementById("q-provider").value,
            retrieval_strategy: document.getElementById("q-strategy").value,
            web_search_mode: document.getElementById("q-web-mode").value,
            caller_roles: callerRoles,
            namespace: document.getElementById("q-namespace").value.trim() || "default",
            top_k: parseInt(document.getElementById("q-topk").value, 10) || 5
          })
        });
        let citesHTML = "";
        const traceInfo = (res.tree_trace && res.tree_trace.length) ? (' | trace: ' + res.tree_trace.join(' → ')) : '';
        const tokInfo = res.context_tokens_est ? (' | ~' + res.context_tokens_est + ' ctx tokens') : '';
        const cacheTag = res.cache_hit ? ' | CACHE HIT' : '';
        const webTag = res.web_search_used ? ' | WEB' : '';
        if ((res.citations && res.citations.length) || (res.web_citations && res.web_citations.length)) {
          const kbCards = (res.citations || []).map((c, i) => {
            const lineInfo = c.line_start ? (' :L' + c.line_start + '-' + c.line_end) : '';
            return '<div class="citation-card"><strong>[KB-' + (i+1) + '] ' + escapeHTML(c.document_title || c.document_id) + (c.heading ? ' › ' + escapeHTML(c.heading) : '') + lineInfo + '</strong> <span style="color:var(--muted)">(cosine: ' + Number(c.vector_score||0).toFixed(3) + ' | score: ' + Number(c.score||0).toFixed(4) + ')</span><div style="margin-top:4px;color:#cbd5e1">' + escapeHTML(c.content) + '</div></div>';
          }).join("");
          const webCards = (res.web_citations || []).map((w, i) =>
            '<div class="citation-card" style="border-color:rgba(16,185,129,0.35)"><strong>[WEB-' + (i+1) + '] <a href="' + escapeHTML(w.url) + '" target="_blank" rel="noreferrer" style="color:var(--green)">' + escapeHTML(w.title || w.url) + '</a></strong> <span style="color:var(--muted)">(' + escapeHTML(w.engine || 'web') + ')</span><div style="margin-top:4px;color:#cbd5e1">' + escapeHTML(w.snippet || '') + '</div></div>'
          ).join("");
          citesHTML = '<details style="margin-top:10px"><summary style="cursor:pointer;color:var(--accent);font-size:12px">Xem ' + (res.citations||[]).length + ' nguồn KB + ' + (res.web_citations||[]).length + ' nguồn Web (' + res.retrieval_mode + tokInfo + traceInfo + cacheTag + webTag + ' • ' + res.latency_ms + 'ms)</summary>' + kbCards + webCards + '</details>';
        }
        const secHTML = (res.security_warnings && res.security_warnings.length)
          ? '<div style="margin-top:8px"><span class="badge" style="background:rgba(245,158,11,0.18);color:#fbbf24;">🛡️ Prompt Guard: ' + escapeHTML(res.security_warnings.join(", ")) + '</span></div>'
          : '';
        box.innerHTML += '<div class="msg msg-ai"><strong>' + escapeHTML(res.provider + ' / ' + res.model) + ':</strong>\n' + escapeHTML(res.answer) + secHTML + citesHTML + '</div>';
        box.scrollTop = box.scrollHeight;
      } catch (e) {
        box.innerHTML += '<div class="msg" style="background:rgba(239,68,68,0.15);color:#fca5a5">Lỗi: ' + escapeHTML(e.message) + '</div>';
      } finally {
        btn.disabled = false; btn.textContent = "Hỏi RAG";
      }
    }

    async function loadDocs() {
      try {
        const data = await apiFetch("/api/v1/documents");
        const tbody = document.getElementById("docs-tbody");
        docsById = {};
        if (!data.items || !data.items.length) {
          tbody.innerHTML = '<tr><td colspan="7" style="text-align:center;color:var(--muted);padding:20px;">Chưa có tài liệu nào.</td></tr>';
          return;
        }
        data.items.forEach(d => { docsById[d.id] = d; });
        tbody.innerHTML = data.items.map(d => {
          const roles = (d.allowed_roles && d.allowed_roles.length) ? d.allowed_roles : ["*"];
          const isPublic = roles.includes("*");
          const roleBadge = isPublic
            ? '<span class="badge">🌐 Công khai (*)</span>'
            : '<span class="badge" style="background:rgba(245,158,11,0.18);color:#fbbf24;">🔒 ' + escapeHTML(roles.join(", ")) + '</span>';
          const secSig = (d.metadata && d.metadata.security_signals) ? d.metadata.security_signals : ((d.metadata && d.metadata.security_flag) || "");
          const secFlagBadge = (d.metadata && d.metadata.security_flag)
            ? ' <span class="badge" title="' + escapeHTML(secSig) + '" style="background:rgba(239,68,68,0.18);color:#fca5a5;cursor:help;">⚠️ Injection flag</span>'
            : '';
          const idArg = escapeJSAttr(d.id);
          const origBtn = (d.metadata && d.metadata.file_id)
            ? '<button class="btn-secondary btn-sm" onclick="openOriginalFile(' + idArg + ')">Tải file gốc</button>'
            : '';
          return ` + "`" + `<tr>
            <td class="mono">${escapeHTML(d.id)}</td>
            <td><strong>${escapeHTML(d.title)}</strong>${secFlagBadge}</td>
            <td class="mono">${escapeHTML(d.namespace)}</td>
            <td>${roleBadge}</td>
            <td>${d.chunk_count} chunks (${d.chunk_size}/${d.chunk_overlap})</td>
            <td>${escapeHTML(d.embed_provider || "FTS only")}${d.metadata && d.metadata.extraction_method ? ' <span class="badge" style="margin-left:4px">' + escapeHTML(d.metadata.extraction_method) + '</span>' : ''}</td>
            <td style="display:flex;gap:6px;flex-wrap:wrap">
              ${origBtn}
              <button class="btn-secondary btn-sm" onclick="openPermModal(${idArg})">Phân quyền</button>
              <button class="btn-secondary btn-sm" onclick="inspectSections(${idArg})">Đọc Sections</button>
              <button class="btn-secondary btn-sm" onclick="inspectChunks(${idArg})">Xem Chunks</button>
              <button class="btn-danger btn-sm" onclick="deleteDoc(${idArg})">Xóa</button>
            </td>
          </tr>` + "`" + `;
        }).join("");
      } catch (e) { toast("Lỗi tải tài liệu: " + e.message); }
    }

    async function inspectChunks(id, fallbackTitle) {
      try {
        const doc = docsById[id];
        const title = (doc && doc.title) || fallbackTitle || id;
        const data = await apiFetch("/api/v1/documents/" + encodeURIComponent(id) + "/chunks");
        document.getElementById("chunks-title").textContent = "Chunks của: " + title + " (" + (data.items||[]).length + ")";
        document.getElementById("chunks-list").innerHTML = (data.items||[]).map(c =>
          '<div class="citation-card"><strong>Chunk #' + c.chunk_index + (c.heading ? ' — ' + escapeHTML(c.heading) : '') + '</strong> <span style="color:var(--muted)">(~' + c.token_estimate + ' tokens)</span><pre style="margin-top:6px">' + escapeHTML(c.content) + '</pre></div>'
        ).join("");
        document.getElementById("chunks-modal").classList.remove("hidden");
      } catch (e) { toast("Lỗi: " + e.message); }
    }

    async function openOriginalFile(id) {
      try {
        const data = await apiFetch("/api/v1/documents/" + encodeURIComponent(id) + "/original");
        if (data.url) { window.open(data.url, "_blank", "noopener,noreferrer"); }
        else { toast("Không tìm thấy URL tải file gốc."); }
      } catch (e) { toast("Lỗi lấy file gốc: " + e.message); }
    }

    async function deleteDoc(id) {
      if (!confirm("Xóa tài liệu " + id + " và toàn bộ chunks?")) return;
      try {
        await apiFetch("/api/v1/documents/" + encodeURIComponent(id), { method: "DELETE" });
        toast("Đã xóa tài liệu!");
        loadDocs(); loadOverview();
      } catch (e) { toast("Lỗi xóa: " + e.message); }
    }

    function openIngestModal() {
      document.getElementById("in-file").value = "";
      document.getElementById("in-roles").value = "*";
      renderRoleChips("in-role-chips", "in-roles");
      document.getElementById("ocr-box").classList.add("hidden");
      document.getElementById("ocr-status").textContent = "Có thể bấm xem trước OCR hoặc bấm thẳng nút Nạp bên dưới.";
      document.getElementById("ingest-modal").classList.remove("hidden");
    }

    function openPermModal(id, fallbackTitle, fallbackRoles, fallbackCat) {
      const doc = docsById[id];
      const title = (doc && doc.title) || fallbackTitle || id;
      const rolesStr = (doc && doc.allowed_roles && doc.allowed_roles.length) ? doc.allowed_roles.join(", ") : (fallbackRoles || "*");
      const catPath = (doc && doc.category_path) || fallbackCat || "general";
      document.getElementById("perm-doc-id").value = id;
      document.getElementById("perm-title").textContent = "Phân quyền: " + title;
      document.getElementById("perm-roles").value = rolesStr || "*";
      document.getElementById("perm-cat").value = catPath || "general";
      renderRoleChips("perm-role-chips", "perm-roles");
      document.getElementById("perm-modal").classList.remove("hidden");
    }

    async function saveDocPermissions() {
      const id = document.getElementById("perm-doc-id").value;
      const roles = (document.getElementById("perm-roles").value || "*").split(",").map(s => s.trim()).filter(Boolean);
      const cat = document.getElementById("perm-cat").value.trim();
      try {
        await apiFetch("/api/v1/documents/" + encodeURIComponent(id) + "/permissions", {
          method: "PATCH",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ allowed_roles: roles.length ? roles : ["*"], category_path: cat || undefined })
        });
        toast("Đã cập nhật quyền truy cập!");
        closeModal("perm-modal");
        loadDocs();
      } catch (e) { toast("Lỗi cập nhật quyền: " + e.message); }
    }

    async function loadRolePolicies() {
      try {
        const data = await apiFetch("/api/v1/rbac/policies");
        const tbody = document.getElementById("rbac-tbody");
        if (!data.items || !data.items.length) {
          tbody.innerHTML = '<tr><td colspan="6" style="text-align:center;color:var(--muted)">Chưa có role policy nào.</td></tr>';
          return;
        }
        tbody.innerHTML = data.items.map(p => ` + "`" + `<tr>
          <td class="mono">${escapeHTML(p.namespace)}</td>
          <td><strong>${escapeHTML(p.role)}</strong></td>
          <td class="mono">${escapeHTML((p.allowed_prefixes||[]).join(", "))}</td>
          <td class="mono">${escapeHTML((p.denied_prefixes||[]).join(", "))}</td>
          <td>${p.allow_web_search ? "Cho phép" : "Khoá"}</td>
          <td><button class="btn-danger btn-sm" onclick="deleteRolePolicy(${escapeJSAttr(p.namespace)},${escapeJSAttr(p.role)})">Xóa</button></td>
        </tr>` + "`" + `).join("");
      } catch (e) { toast("Lỗi tải policies: " + e.message); }
    }

    async function saveRolePolicy() {
      const ns = document.getElementById("rbac-ns").value.trim() || "default";
      const role = document.getElementById("rbac-role").value.trim();
      if (!role) { toast("Vui lòng nhập tên Role"); return; }
      const allow = document.getElementById("rbac-allow").value.split(",").map(s => s.trim()).filter(Boolean);
      const deny = document.getElementById("rbac-deny").value.split(",").map(s => s.trim()).filter(Boolean);
      try {
        await apiFetch("/api/v1/rbac/policies", {
          method: "PUT",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            namespace: ns,
            role: role,
            allowed_prefixes: allow.length ? allow : ["*"],
            denied_prefixes: deny,
            allow_web_search: document.getElementById("rbac-web").checked,
            max_context_tokens: parseInt(document.getElementById("rbac-maxtok").value, 10) || 0
          })
        });
        toast("Đã lưu policy cho role " + role);
        loadRolePolicies();
      } catch (e) { toast("Lỗi lưu policy: " + e.message); }
    }

    async function deleteRolePolicy(ns, role) {
      try {
        await apiFetch("/api/v1/rbac/policies/" + encodeURIComponent(ns) + "/" + encodeURIComponent(role), { method: "DELETE" });
        toast("Đã xóa policy!");
        loadRolePolicies();
      } catch (e) { toast("Lỗi xóa policy: " + e.message); }
    }

    async function mintScopeToken() {
      const ns = document.getElementById("tok-ns").value.trim() || "default";
      const roles = document.getElementById("tok-roles").value.split(",").map(s => s.trim()).filter(Boolean);
      try {
        const res = await apiFetch("/api/v1/auth/scope-token", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ namespace: ns, roles: roles, ttl_seconds: 3600 })
        });
        document.getElementById("tok-out").value = res.token || "";
        toast("Đã tạo Scope Token (hết hạn sau 1 giờ)!");
      } catch (e) { toast("Lỗi tạo token: " + e.message); }
    }
    function closeModal(id) { document.getElementById(id).classList.add("hidden"); }

    function isBinaryOCRFile(file) {
      if (!file) return false;
      const n = (file.name || "").toLowerCase();
      return n.endsWith(".pdf") || n.endsWith(".png") || n.endsWith(".jpg") || n.endsWith(".jpeg") || n.endsWith(".webp");
    }

    function readFileIntoForm(ev) {
      const file = ev.target.files[0];
      if (!file) return;
      document.getElementById("in-title").value = file.name.replace(/\.[^.]+$/, "");
      if (isBinaryOCRFile(file)) {
        document.getElementById("ocr-box").classList.remove("hidden");
        document.getElementById("in-content").value = "";
        document.getElementById("ocr-status").textContent = "Đã chọn " + file.name + " (" + Math.max(1, Math.round(file.size/1024)) + " KB).";
        return;
      }
      document.getElementById("ocr-box").classList.add("hidden");
      const reader = new FileReader();
      reader.onload = () => { document.getElementById("in-content").value = reader.result; };
      reader.readAsText(file);
    }

    async function previewFileOCR() {
      const file = document.getElementById("in-file").files[0];
      if (!file) { toast("Chưa chọn file PDF/ảnh"); return; }
      const btn = document.getElementById("btn-ocr-preview");
      const st = document.getElementById("ocr-status");
      btn.disabled = true; btn.textContent = "Đang trích xuất...";
      st.textContent = "Đang xử lý 2-Tier OCR...";
      try {
        const fd = new FormData();
        fd.append("file", file);
        fd.append("ocr_mode", document.getElementById("in-ocrmode").value);
        fd.append("ocr_provider", document.getElementById("in-ocrprov").value);
        const res = await apiFetch("/api/v1/documents/ocr-preview", { method: "POST", body: fd });
        document.getElementById("in-content").value = res.markdown || "";
        st.textContent = "Xong (" + res.extraction_method + (res.ocr_provider ? " via " + res.ocr_provider : "") + " • " + res.estimated_pages + " trang • " + res.char_count + " ký tự)";
        toast("Đã trích xuất Markdown! Bạn có thể chỉnh sửa trước khi lưu.");
      } catch (e) {
        st.textContent = "Lỗi: " + e.message;
        toast("Lỗi OCR: " + e.message);
      } finally {
        btn.disabled = false; btn.textContent = "Xem trước OCR / Bóc chữ sang Markdown";
      }
    }

    async function submitIngest() {
      const chunkSizeVal = parseInt(document.getElementById("in-size").value, 10);
      if (isNaN(chunkSizeVal) || chunkSizeVal < 800 || chunkSizeVal > 1200) {
        toast("Chunk Size chỉ hợp lệ trong khoảng 800 đến 1200 ký tự!");
        document.getElementById("in-size").focus();
        return;
      }
      const parsedOverlap = parseInt(document.getElementById("in-overlap").value, 10);
      const chunkOverlapVal = Math.max(0, Math.min(300, isNaN(parsedOverlap) ? 150 : parsedOverlap));
      const btn = document.getElementById("btn-ingest");
      btn.disabled = true; btn.textContent = "Đang xử lý OCR / Chunking & Embedding...";
      try {
        const file = document.getElementById("in-file").files[0];
        const fileID = (document.getElementById("in-fileid") ? document.getElementById("in-fileid").value.trim() : "");
        const manualContent = document.getElementById("in-content").value.trim();
        let res;
        if (fileID) {
          const out = await apiFetch("/api/v1/documents/from-file", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              file_id: fileID,
              title: document.getElementById("in-title").value.trim(),
              source: document.getElementById("in-source").value.trim(),
              namespace: document.getElementById("in-ns").value.trim() || "default",
              category_path: document.getElementById("in-cat").value.trim(),
              cross_paths: document.getElementById("in-cross").value.split(",").map(s => s.trim()).filter(Boolean),
              allowed_roles: (document.getElementById("in-roles").value || "*").split(",").map(s => s.trim()).filter(Boolean),
              upsert_by_source: document.getElementById("in-upsert").checked,
              summary: document.getElementById("in-summary").value.trim(),
              auto_classify: document.getElementById("in-autoclassify").checked,
              ocr_mode: document.getElementById("in-ocrmode").value,
              ocr_provider: document.getElementById("in-ocrprov").value,
              chunk_size: chunkSizeVal,
              chunk_overlap: chunkOverlapVal
            })
          });
          res = out.document;
          toast("Nạp từ File Service (" + out.extraction_method + ") thành công " + res.chunk_count + " chunks!");
        } else if (isBinaryOCRFile(file) && !manualContent) {
          const fd = new FormData();
          fd.append("file", file);
          fd.append("title", document.getElementById("in-title").value.trim());
          fd.append("namespace", document.getElementById("in-ns").value.trim() || "default");
          fd.append("source", document.getElementById("in-source").value.trim() || file.name);
          fd.append("category_path", document.getElementById("in-cat").value.trim());
          fd.append("cross_paths", document.getElementById("in-cross").value.trim());
          fd.append("summary", document.getElementById("in-summary").value.trim());
          fd.append("allowed_roles", document.getElementById("in-roles").value.trim() || "*");
          fd.append("upsert_by_source", document.getElementById("in-upsert").checked ? "true" : "false");
          fd.append("auto_classify", document.getElementById("in-autoclassify").checked ? "true" : "false");
          fd.append("ocr_mode", document.getElementById("in-ocrmode").value);
          fd.append("ocr_provider", document.getElementById("in-ocrprov").value);
          fd.append("chunk_size", String(chunkSizeVal));
          fd.append("chunk_overlap", String(chunkOverlapVal));
          const out = await apiFetch("/api/v1/documents/upload", { method: "POST", body: fd });
          res = out.document;
          toast("Upload & OCR (" + out.extraction_method + ") thành công " + res.chunk_count + " chunks!");
        } else {
          res = await apiFetch("/api/v1/documents", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              title: document.getElementById("in-title").value.trim(),
              source: document.getElementById("in-source").value.trim(),
              namespace: document.getElementById("in-ns").value.trim() || "default",
              category_path: document.getElementById("in-cat").value.trim(),
              cross_paths: document.getElementById("in-cross").value.split(",").map(s => s.trim()).filter(Boolean),
              allowed_roles: (document.getElementById("in-roles").value || "*").split(",").map(s => s.trim()).filter(Boolean),
              upsert_by_source: document.getElementById("in-upsert").checked,
              summary: document.getElementById("in-summary").value.trim(),
              auto_classify: document.getElementById("in-autoclassify").checked,
              chunk_size: chunkSizeVal,
              chunk_overlap: chunkOverlapVal,
              content: document.getElementById("in-content").value
            })
          });
          toast("Nạp thành công " + res.chunk_count + " chunks (" + (res.embed_provider || "FTS") + ")!");
        }
        closeModal("ingest-modal");
        loadDocs(); loadOverview();
      } catch (e) { toast("Lỗi nạp tài liệu: " + e.message); }
      finally { btn.disabled = false; btn.textContent = "Chunking + Embedding & Lưu vào Supabase"; }
    }

    async function loadProviders() {
      try {
        const data = await apiFetch("/console/api/providers");
        const grid = document.getElementById("provider-grid");
        grid.innerHTML = (data.providers || []).map(p => {
          const meta = PROVIDER_META[p.provider] || { title: p.provider, fields: [] };
          const fieldsHTML = meta.fields.map(f => {
            const val = (p.config && p.config[f.key]) || "";
            return ` + "`" + `<div class="form-group"><label>${f.label}</label><input id="prov-${p.provider}-${f.key}" type="${f.secret ? "password" : "text"}" value="${val.replace(/"/g, "&quot;")}" placeholder="${f.secret ? "Nhập API key mới (để trống nếu giữ nguyên)" : ""}" /></div>` + "`" + `;
          }).join("");
          return ` + "`" + `<div class="provider-card">
            <div class="provider-head"><strong>${meta.title}</strong></div>
            <label class="toggle-row"><input id="prov-${p.provider}-enabled" type="checkbox" ${p.enabled ? "checked" : ""} /> <span>Bật provider này</span></label>
            <label class="toggle-row"><input id="prov-${p.provider}-defchat" type="checkbox" ${p.is_default_chat ? "checked" : ""} /> <span>Đặt làm Default Chat AI</span></label>
            ${meta.supportsEmbed ? ` + "`<label class=\"toggle-row\"><input id=\"prov-${p.provider}-defembed\" type=\"checkbox\" ${p.is_default_embed ? \"checked\" : \"\"} /> <span>Đặt làm Default Embedding AI (768d)</span></label>`" + ` : ""}
            ${fieldsHTML}
            <button class="btn-primary" style="width:100%" onclick="saveProvider('${p.provider}')">Lưu &amp; Hot-Reload ${p.provider.toUpperCase()}</button>
          </div>` + "`" + `;
        }).join("");
      } catch (e) { toast("Lỗi tải AI providers: " + e.message); }
    }

    async function saveProvider(name) {
      const meta = PROVIDER_META[name] || { fields: [] };
      const enabled = document.getElementById("prov-" + name + "-enabled").checked;
      const defChat = document.getElementById("prov-" + name + "-defchat").checked;
      const embEl = document.getElementById("prov-" + name + "-defembed");
      const defEmbed = embEl ? embEl.checked : false;
      const cfg = {};
      meta.fields.forEach(f => { cfg[f.key] = document.getElementById("prov-" + name + "-" + f.key).value.trim(); });
      try {
        await apiFetch("/console/api/providers/" + name, {
          method: "PUT",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ enabled, is_default_chat: defChat, is_default_embed: defEmbed, config: cfg })
        });
        toast("Đã lưu & hot-reload " + name.toUpperCase() + " thành công!");
        loadProviders(); loadOverview();
      } catch (e) { toast("Lỗi lưu: " + e.message); }
    }

    function renderMCPSnippets() {
      const base = (overviewData && overviewData.app_url) || location.origin;
      document.getElementById("mcp-snippet").textContent = JSON.stringify({
        mcpServers: { "rag-service": { url: base + "/mcp", headers: { "X-API-Key": apiKey || "<YOUR_API_KEY>" } } }
      }, null, 2);
      document.getElementById("curl-snippet").textContent =
        "curl -X POST " + base + "/api/v1/rag/query \\\n" +
        "  -H 'Content-Type: application/json' -H 'X-API-Key: <YOUR_API_KEY>' \\\n" +
        "  -d '{\"query\":\"Chính sách đổi trả như thế nào?\",\"provider\":\"gemini\",\"namespace\":\"default\",\"top_k\":5}'";
    }

    async function loadTOC(path) {
      try {
        const ns = document.getElementById("toc-ns").value.trim() || "default";
        const data = await apiFetch("/api/v1/kb/toc?namespace=" + encodeURIComponent(ns) + "&path=" + encodeURIComponent(path || ""));
        const crumbs = ['<a href="#" style="color:var(--accent)" onclick="loadTOC(\'\');return false;">/ (Root)</a>'];
        let acc = "";
        (data.breadcrumbs || []).forEach(seg => {
          acc = acc ? (acc + "/" + seg) : seg;
          const p = acc;
          crumbs.push('<a href="#" style="color:var(--accent)" onclick="loadTOC(' + escapeJSAttr(p) + ');return false;">' + escapeHTML(seg) + '</a>');
        });
        document.getElementById("toc-breadcrumb").innerHTML = crumbs.join(" / ") + ' <span style="margin-left:8px">(' + (data.total_docs_in_subtree || 0) + ' tài liệu)</span>';

        const bEl = document.getElementById("toc-branches");
        bEl.innerHTML = (data.branches || []).map(b =>
          '<button class="btn-secondary" onclick="loadTOC(' + escapeJSAttr(b.path) + ')">📁 ' + escapeHTML(b.name) + ' <span class="badge" style="margin-left:6px">' + b.doc_count + '</span></button>'
        ).join("") || '<span style="color:var(--muted);font-size:12px;">Không có nhánh con ở cấp này.</span>';

        renderTOCDocs(data.documents || []);
        document.getElementById("toc-markdown").textContent = data.toc_markdown || "";
      } catch (e) { toast("Lỗi tải TOC: " + e.message); }
    }

    async function searchTOCIndex() {
      const q = document.getElementById("toc-search").value.trim();
      if (!q) { loadTOC(""); return; }
      try {
        const ns = document.getElementById("toc-ns").value.trim() || "default";
        const data = await apiFetch("/api/v1/kb/index-search?namespace=" + encodeURIComponent(ns) + "&q=" + encodeURIComponent(q));
        document.getElementById("toc-breadcrumb").textContent = "Kết quả tìm kiếm Index cho: " + q;
        document.getElementById("toc-branches").innerHTML = "";
        renderTOCDocs(data.items || []);
      } catch (e) { toast("Lỗi tìm Index: " + e.message); }
    }

    function renderTOCDocs(docs) {
      const el = document.getElementById("toc-docs");
      if (!docs.length) {
        el.innerHTML = '<div style="color:var(--muted);font-size:13px;">Chưa có tài liệu trực tiếp tại nhánh này.</div>';
        return;
      }
      el.innerHTML = docs.map(d =>
        '<div class="citation-card" style="display:flex;justify-content:space-between;align-items:flex-start;gap:12px;">' +
          '<div>' +
            '<strong>' + escapeHTML(d.title) + '</strong> ' +
            (d.is_cross_ref ? '<span class="badge" style="background:rgba(245,158,11,0.18);color:#fbbf24;">[xref: ' + escapeHTML(d.category_path) + ']</span> ' : '<span class="mono" style="color:var(--muted)">[' + escapeHTML(d.category_path) + ']</span> ') +
            '<div style="color:#cbd5e1;margin-top:4px;">' + escapeHTML(d.summary || "") + '</div>' +
            ((d.toc_outline && d.toc_outline.length) ? '<div style="color:var(--muted);font-size:11px;margin-top:4px;">Mục lục: ' + d.toc_outline.map(escapeHTML).join(" › ") + '</div>' : '') +
          '</div>' +
          '<button class="btn-secondary btn-sm" style="white-space:nowrap" onclick="inspectSections(' + escapeJSAttr(d.id) + ')">Đọc Sections</button>' +
        '</div>'
      ).join("");
    }

    async function inspectSections(id) {
      try {
        const data = await apiFetch("/api/v1/documents/" + encodeURIComponent(id) + "/sections");
        document.getElementById("chunks-title").textContent = "Sections: " + data.title + " (~" + data.total_tokens + " tokens)";
        document.getElementById("chunks-list").innerHTML = (data.sections || []).map(s =>
          '<div class="citation-card"><strong># ' + escapeHTML(s.heading) + '</strong> <span style="color:var(--muted)">(~' + s.token_estimate + ' tokens)</span><pre style="margin-top:6px">' + escapeHTML(s.content) + '</pre></div>'
        ).join("");
        document.getElementById("chunks-modal").classList.remove("hidden");
      } catch (e) { toast("Lỗi đọc sections: " + e.message); }
    }

    function escapeHTML(s) {
      return String(s || "")
        .replace(/&/g,"&amp;")
        .replace(/</g,"&lt;")
        .replace(/>/g,"&gt;")
        .replace(/"/g,"&quot;")
        .replace(/'/g,"&#39;")
        .replace(/\x60/g,"&#96;");
    }

    function escapeJSAttr(s) {
      return escapeHTML(JSON.stringify(String(s || "")));
    }

    if (apiKey) { document.getElementById("login-key").value = apiKey; login(); }
  </script>
</body>
</html>
`
