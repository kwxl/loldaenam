package web

const baseCSS = `
:root {
  color-scheme: light;
  --bg: #f8f9fa;
  --surface: #ffffff;
  --border: #d0d7de;
  --text: #1f2328;
  --muted: #59636e;
  --accent: #0969da;
  --accent-text: #ffffff;
  --danger: #cf222e;
  --success: #1a7f37;
  --focus: #0969da;
}
* { box-sizing: border-box; }
body {
  margin: 0;
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
  background: var(--bg);
  color: var(--text);
  line-height: 1.5;
}
main {
  max-width: 960px;
  margin: 32px auto;
  padding: 0 16px;
}
.card {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 24px;
}
h1 { margin: 0 0 8px; font-size: 1.5rem; }
h2 { margin: 0 0 12px; font-size: 1.1rem; }
p { margin: 0 0 16px; color: var(--muted); }
label {
  display: block;
  font-weight: 600;
  margin-bottom: 6px;
}
input {
  width: 100%;
  padding: 10px 12px;
  border: 1px solid var(--border);
  border-radius: 6px;
  font-size: 1rem;
  color: var(--text);
  background: var(--surface);
}
input:focus, button:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}
.field { margin-bottom: 16px; }
.row { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
button {
  cursor: pointer;
  padding: 10px 16px;
  border-radius: 6px;
  border: 1px solid var(--border);
  background: var(--surface);
  color: var(--text);
  font-size: 0.95rem;
  font-weight: 600;
}
button.primary {
  background: var(--accent);
  border-color: var(--accent);
  color: var(--accent-text);
}
button:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}
.alert {
  padding: 12px 14px;
  border-radius: 6px;
  border: 1px solid var(--border);
  margin-bottom: 16px;
  font-size: 0.95rem;
}
.alert.error {
  border-color: var(--danger);
  color: var(--danger);
  background: #fff5f5;
}
.alert.success {
  border-color: var(--success);
  color: var(--success);
  background: #f0fff4;
}
.boards {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: 16px;
  margin-top: 16px;
}
.board {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 16px;
  min-height: 320px;
}
.board.drag-over {
  border-color: var(--accent);
  background: #f0f7ff;
}
.board-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 12px;
  padding-bottom: 8px;
  border-bottom: 1px solid var(--border);
}
.count { font-size: 0.9rem; color: var(--muted); font-weight: 600; }
.member-list { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 8px; }
.member {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  border: 1px solid var(--border);
  border-radius: 6px;
  background: var(--bg);
}
.member[draggable="true"] { cursor: grab; }
.member-actions { display: flex; gap: 4px; }
.member-actions button { padding: 4px 8px; font-size: 0.8rem; }
.toolbar {
  display: flex;
  justify-content: space-between;
  align-items: center;
  flex-wrap: wrap;
  gap: 12px;
  margin-top: 16px;
}
.empty { color: var(--muted); font-size: 0.9rem; padding: 12px 0; }
@media (max-width: 720px) {
  .boards, .row { grid-template-columns: 1fr; }
}
`

const reservePageHTML = `<!doctype html>
<html lang="ko">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>내전 예약</title>
  <style>` + baseCSS + `</style>
</head>
<body>
  <main style="max-width: 520px;">
    <section class="card">
      <h1>내전 예약</h1>
      <p>예약 정보를 입력하면 설정된 디스코드 안내 채널에 등록됩니다.</p>
      {{if .Error}}<div class="alert error" role="alert">{{.Error}}</div>{{end}}
      <form method="post">
        <div class="field">
          <label for="title">제목</label>
          <input id="title" name="title" type="text" maxlength="100" value="{{.DefaultTitle}}" required>
        </div>
        <div class="row">
          <div class="field">
            <label for="date">날짜</label>
            <input id="date" name="date" type="date" value="{{.DefaultDate}}" required>
          </div>
          <div class="field">
            <label for="time">시간</label>
            <input id="time" name="time" type="time" value="{{.DefaultTime}}" required>
          </div>
        </div>
        <button type="submit" class="primary">추가</button>
      </form>
    </section>
  </main>
</body>
</html>`

const donePageHTML = `<!doctype html>
<html lang="ko">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>예약 완료</title>
  <style>` + baseCSS + `</style>
</head>
<body>
  <main style="max-width: 520px;">
    <section class="card">
      <h1>내전 예약이 등록되었습니다</h1>
      <div class="alert success" role="status">
        <strong>{{.Title}}</strong><br>
        일시: {{.ScheduledAt}}
      </div>
      <p>디스코드 안내 채널을 확인하세요. 이 창은 닫으셔도 됩니다.</p>
    </section>
  </main>
</body>
</html>`

const errorPageHTML = `<!doctype html>
<html lang="ko">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>안내</title>
  <style>` + baseCSS + `</style>
</head>
<body>
  <main style="max-width: 520px;">
    <section class="card">
      <h1>요청을 처리할 수 없습니다</h1>
      <div class="alert error" role="alert">{{.Message}}</div>
    </section>
  </main>
</body>
</html>`

const teamPageHTML = `<!doctype html>
<html lang="ko">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.Title}} - 팀 구성</title>
  <style>` + baseCSS + `</style>
</head>
<body>
  <main>
    <section class="card">
      <h1>{{.Title}} - 팀 구성</h1>
      <p>주최자: {{.HostName}} · 전체인원에 남은 인원은 관전자로 배정됩니다.</p>
      <div id="mode-banner" class="alert" role="status">
        {{if .IsEditor}}주최자 편집 모드: 카드를 드래그하거나 버튼으로 팀을 배정하세요.{{else}}관전 모드: 주최자가 팀을 구성하는 모습을 실시간으로 확인할 수 있습니다.{{end}}
      </div>
      <div id="error-box" class="alert error" role="alert" style="display:none;"></div>

      <div class="boards">
        <div class="board" data-target="pool">
          <div class="board-header">
            <h2>전체인원</h2>
            <span class="count" id="count-pool">0명</span>
          </div>
          <ul class="member-list" id="list-pool"></ul>
        </div>
        <div class="board" data-target="team1">
          <div class="board-header">
            <h2>1팀</h2>
            <span class="count" id="count-team1">0/5</span>
          </div>
          <ul class="member-list" id="list-team1"></ul>
        </div>
        <div class="board" data-target="team2">
          <div class="board-header">
            <h2>2팀</h2>
            <span class="count" id="count-team2">0/5</span>
          </div>
          <ul class="member-list" id="list-team2"></ul>
        </div>
      </div>

      <div class="toolbar">
        <span id="status-text"></span>
        {{if .IsEditor}}
        <button id="start-btn" type="button" class="primary" disabled>게임 시작</button>
        {{end}}
      </div>
    </section>
  </main>

  <script>
    const boardId = {{printf "%q" .BoardID}};
    const isEditor = {{.IsEditor}};
    const editToken = {{printf "%q" .EditToken}};
    let state = {{.InitialJSON}};
    let draggedUserId = null;

    const errorBox = document.getElementById("error-box");
    const statusText = document.getElementById("status-text");
    const startBtn = document.getElementById("start-btn");

    function showError(msg) {
      if (!msg) {
        errorBox.style.display = "none";
        errorBox.textContent = "";
        return;
      }
      errorBox.textContent = msg;
      errorBox.style.display = "block";
    }

    async function moveMember(userId, target) {
      showError("");
      const res = await fetch("/teams/" + boardId + "/move", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          "X-Edit-Token": editToken,
        },
        body: JSON.stringify({ userId, target }),
      });
      const data = await res.json();
      if (!res.ok) {
        showError(data.error || "이동에 실패했습니다.");
        return;
      }
      state = data;
      render();
    }

    function renderList(elId, members, currentBoard) {
      const list = document.getElementById(elId);
      list.innerHTML = "";
      if (!members || members.length === 0) {
        const empty = document.createElement("li");
        empty.className = "empty";
        empty.textContent = "인원이 없습니다.";
        list.appendChild(empty);
        return;
      }

      const canEdit = isEditor && !state.started && !state.closed;
      for (const m of members) {
        const li = document.createElement("li");
        li.className = "member";
        li.dataset.userId = m.id;
        if (canEdit) {
          li.draggable = true;
          li.addEventListener("dragstart", () => { draggedUserId = m.id; });
          li.addEventListener("dragend", () => { draggedUserId = null; });
        }

        const name = document.createElement("span");
        name.textContent = m.name;
        li.appendChild(name);

        if (canEdit) {
          const actions = document.createElement("div");
          actions.className = "member-actions";
          const targets = [
            { id: "pool", label: "전체" },
            { id: "team1", label: "1팀" },
            { id: "team2", label: "2팀" },
          ];
          for (const t of targets) {
            if (t.id === currentBoard) continue;
            const btn = document.createElement("button");
            btn.type = "button";
            btn.textContent = t.label;
            btn.setAttribute("aria-label", m.name + " " + t.label + "으로 이동");
            btn.addEventListener("click", () => moveMember(m.id, t.id));
            actions.appendChild(btn);
          }
          li.appendChild(actions);
        }

        list.appendChild(li);
      }
    }

    function render() {
      const pool = state.pool || [];
      const team1 = state.team1 || [];
      const team2 = state.team2 || [];

      document.getElementById("count-pool").textContent = pool.length + "명";
      document.getElementById("count-team1").textContent = team1.length + "/5";
      document.getElementById("count-team2").textContent = team2.length + "/5";

      renderList("list-pool", pool, "pool");
      renderList("list-team1", team1, "team1");
      renderList("list-team2", team2, "team2");

      if (state.started) {
        statusText.textContent = "경기가 시작되었습니다. 디스코드로 돌아가세요.";
      } else if (state.closed) {
        statusText.textContent = "팀 구성이 종료되었습니다.";
      } else {
        statusText.textContent = "각 팀에 5명씩 배치되면 경기를 시작할 수 있습니다.";
      }

      if (startBtn) {
        startBtn.disabled = state.started || state.closed || team1.length !== 5 || team2.length !== 5;
      }
    }

    if (isEditor) {
      document.querySelectorAll(".board").forEach((board) => {
        board.addEventListener("dragover", (e) => {
          if (state.started || state.closed) return;
          e.preventDefault();
          board.classList.add("drag-over");
        });
        board.addEventListener("dragleave", () => board.classList.remove("drag-over"));
        board.addEventListener("drop", (e) => {
          e.preventDefault();
          board.classList.remove("drag-over");
          if (draggedUserId && !state.started && !state.closed) {
            moveMember(draggedUserId, board.dataset.target);
          }
        });
      });

      if (startBtn) {
        startBtn.addEventListener("click", async () => {
          showError("");
          startBtn.disabled = true;
          const res = await fetch("/teams/" + boardId + "/start", {
            method: "POST",
            headers: { "X-Edit-Token": editToken },
          });
          const data = await res.json();
          if (!res.ok) {
            showError(data.error || "경기를 시작할 수 없습니다.");
            render();
            return;
          }
          state = data;
          render();
        });
      }
    }

    render();

    const events = new EventSource("/teams/" + boardId + "/events");
    events.onmessage = (e) => {
      state = JSON.parse(e.data);
      render();
    };
  </script>
</body>
</html>`
