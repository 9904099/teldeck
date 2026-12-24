package io.github.teldeck.android;

import android.app.Activity;
import android.app.AlertDialog;
import android.graphics.Bitmap;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.text.TextUtils;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.widget.ArrayAdapter;
import android.widget.Button;
import android.widget.CheckBox;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.HorizontalScrollView;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.ScrollView;
import android.widget.Spinner;
import android.widget.TextView;
import android.widget.Toast;
import java.io.File;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

public final class MainActivity extends Activity {
    private final ExecutorService ioPool = Executors.newCachedThreadPool();
    private final Handler uiHandler = new Handler(Looper.getMainLooper());

    private Models.NodeStore nodeStore;
    private Models.NodeProfile localProfile;
    private List<Models.NodeProfile> remoteNodes = new ArrayList<>();
    private TeldeckClient client;

    private String localAccountId = "primary";
    private String activeTab = "queue"; // queue, completed, chats, media, settings
    private Models.WorkspaceSnapshot snapshot = new Models.WorkspaceSnapshot();
    private List<Models.TaskItem> allTasks = new ArrayList<>();
    private List<Models.ChatItem> chats = new ArrayList<>();
    private Models.ChatItem selectedChat;
    private List<Models.MediaItem> mediaList = new ArrayList<>();
    private final Map<String, Models.MediaItem> checkedMediaMap = new LinkedHashMap<>();
    private final Set<Long> mediaCheckedChatIds = new HashSet<>();
    private boolean mediaAllChats = false;
    private boolean mediaHideDownloaded = false;
    private int mediaTotal;

    // Top bar & live status strip
    private Button nodeSwitchBtn;
    private TextView modeStripText;
    private TextView speedStatusText;
    private TextView dirStatusText;
    private FrameLayout contentFrame;
    private final Button[] tabButtons = new Button[5];

    // Dynamic list containers for smooth polling
    private LinearLayout taskListContainer;

    private final Runnable pollRunnable = new Runnable() {
        @Override public void run() {
            pollWorkspaceInBackground();
            uiHandler.postDelayed(this, 3000);
        }
    };

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        nodeStore = new Models.NodeStore(this);
        remoteNodes = nodeStore.loadRemoteNodes();

        localProfile = new Models.NodeProfile();
        localProfile.id = "local";
        localProfile.name = "手机本机";
        localProfile.baseUrl = LocalEngineService.getBaseUrl();

        client = new TeldeckClient(resolveActiveNode());
        setContentView(buildRootLayout());
        updateNodePillAppearance();

        // Start embedded local Go engine asynchronously so phone local mode is always ready
        ioPool.execute(() -> {
            LocalEngineService.ensureStarted(getApplicationContext());
            localProfile.baseUrl = LocalEngineService.getBaseUrl();
            uiHandler.post(this::bootstrapActiveNode);
        });
    }

    @Override
    protected void onResume() {
        super.onResume();
        uiHandler.removeCallbacks(pollRunnable);
        uiHandler.postDelayed(pollRunnable, 2000);
    }

    @Override
    protected void onPause() {
        uiHandler.removeCallbacks(pollRunnable);
        super.onPause();
    }

    @Override
    protected void onDestroy() {
        uiHandler.removeCallbacks(pollRunnable);
        ioPool.shutdownNow();
        super.onDestroy();
    }

    private Models.NodeProfile resolveActiveNode() {
        String id = nodeStore.getActiveNodeId();
        if (!"local".equals(id)) {
            for (Models.NodeProfile n : remoteNodes) {
                if (id.equals(n.id)) return n;
            }
        }
        return localProfile;
    }

    private View buildRootLayout() {
        LinearLayout root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        root.setBackgroundColor(UiKit.BG_WINDOW);

        // 1. Top App Bar with Instant Node Switcher
        LinearLayout topBar = UiKit.row(this);
        topBar.setBackgroundColor(UiKit.BG_BAR);
        int ph = UiKit.dp(this, 14);
        int pv = UiKit.dp(this, 10);
        topBar.setPadding(ph, pv, ph, pv);

        TextView brand = UiKit.label(this, "⚡ Teldeck", 17f, UiKit.TEXT_PRI, true);
        topBar.addView(brand);
        topBar.addView(UiKit.hSpacer(this, 10));

        nodeSwitchBtn = UiKit.button(this, "📱 本机 ▾", "active");
        LinearLayout.LayoutParams switchLp = new LinearLayout.LayoutParams(
            0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        nodeSwitchBtn.setLayoutParams(switchLp);
        nodeSwitchBtn.setOnClickListener(v -> showNodeSwitcherDialog());
        topBar.addView(nodeSwitchBtn);
        topBar.addView(UiKit.hSpacer(this, 8));

        Button refreshBtn = UiKit.button(this, "↻", "secondary");
        refreshBtn.setOnClickListener(v -> bootstrapActiveNode());
        topBar.addView(refreshBtn);
        root.addView(topBar);

        // 2. Mode & Live Telemetry Strip
        LinearLayout strip = new LinearLayout(this);
        strip.setOrientation(LinearLayout.VERTICAL);
        strip.setBackgroundColor(UiKit.BG_CARD);
        strip.setPadding(ph, UiKit.dp(this, 7), ph, UiKit.dp(this, 7));

        modeStripText = UiKit.label(this, "正在启动本地引擎…", 12f, UiKit.ACCENT, true);
        strip.addView(modeStripText);

        LinearLayout teleRow = UiKit.row(this);
        speedStatusText = UiKit.label(this, "0 B/s · 0 下载中", 12f, UiKit.TEXT_SEC, false);
        LinearLayout.LayoutParams spLp = new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        speedStatusText.setLayoutParams(spLp);
        teleRow.addView(speedStatusText);

        dirStatusText = UiKit.label(this, "📁 目录", 12f, UiKit.ACCENT, false);
        dirStatusText.setSingleLine(true);
        dirStatusText.setEllipsize(TextUtils.TruncateAt.START);
        dirStatusText.setMaxWidth(UiKit.dp(this, 180));
        dirStatusText.setOnClickListener(v -> showChangeDefaultDirectoryDialog());
        teleRow.addView(dirStatusText);
        strip.addView(teleRow);
        root.addView(strip);

        // 3. Main Content Frame
        contentFrame = new FrameLayout(this);
        contentFrame.setLayoutParams(new LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f));
        root.addView(contentFrame);

        // 4. Bottom 5-Tab Navigation Bar
        LinearLayout navBar = UiKit.row(this);
        navBar.setBackgroundColor(UiKit.BG_BAR);
        navBar.setPadding(UiKit.dp(this, 6), UiKit.dp(this, 6), UiKit.dp(this, 6), UiKit.dp(this, 8));
        String[][] tabs = {
            {"queue", "下载中"},
            {"completed", "已完成"},
            {"chats", "对话"},
            {"media", "媒体"},
            {"settings", "互联/设置"}
        };
        for (int i = 0; i < tabs.length; i++) {
            final String key = tabs[i][0];
            Button b = UiKit.button(this, tabs[i][1], key.equals(activeTab) ? "active" : "secondary");
            LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
            if (i > 0) lp.leftMargin = UiKit.dp(this, 4);
            b.setLayoutParams(lp);
            b.setPadding(UiKit.dp(this, 4), UiKit.dp(this, 7), UiKit.dp(this, 4), UiKit.dp(this, 7));
            b.setTextSize(12f);
            b.setOnClickListener(v -> switchTab(key));
            tabButtons[i] = b;
            navBar.addView(b);
        }
        root.addView(navBar);

        renderActiveTab();
        return root;
    }

    private void updateNodePillAppearance() {
        boolean isLocal = client.profile.isLocal();
        nodeSwitchBtn.setText(client.profile.badgeTitle() + " ▾");
        nodeSwitchBtn.setBackground(UiKit.roundRect(
            isLocal ? UiKit.ACCENT_SOFT : UiKit.SUCCESS_SOFT,
            isLocal ? UiKit.ACCENT : UiKit.SUCCESS, 8, this));
        nodeSwitchBtn.setTextColor(isLocal ? UiKit.ACCENT : UiKit.SUCCESS);

        if (isLocal) {
            String err = LocalEngineService.getLastStartError();
            modeStripText.setTextColor(UiKit.ACCENT);
            modeStripText.setText(err.isEmpty()
                ? "📱 当前操作：手机本机（不连飞牛独立下载到手机，点击上方可切换远程节点）"
                : ("📱 本机引擎提示：" + err));
        } else {
            modeStripText.setTextColor(UiKit.SUCCESS);
            modeStripText.setText("🌐 正在直接远程控制：[" + client.profile.name + "] (" + client.profile.baseUrl + ") · 点上方随时切回本机");
        }
    }

    private void switchActiveNode(Models.NodeProfile target) {
        localProfile.baseUrl = LocalEngineService.getBaseUrl();
        nodeStore.setActiveNodeId(target.id);
        client = new TeldeckClient(target.isLocal() ? localProfile : target);
        allTasks.clear();
        chats.clear();
        selectedChat = null;
        mediaList.clear();
        checkedMediaMap.clear();
        mediaCheckedChatIds.clear();
        mediaAllChats = false;
        updateNodePillAppearance();
        bootstrapActiveNode();
    }

    private void bootstrapActiveNode() {
        ioPool.execute(() -> {
            try {
                if (client.profile.isLocal()) {
                    LocalEngineService.ensureStarted(getApplicationContext());
                    localProfile.baseUrl = LocalEngineService.getBaseUrl();
                    List<String> accs = client.getLocalAccountIds();
                    if (!accs.isEmpty() && !accs.contains(localAccountId)) {
                        localAccountId = accs.get(0);
                    }
                }
                Models.WorkspaceSnapshot snap = client.getSnapshot(localAccountId);
                List<Models.TaskItem> tasks = client.getDownloads();
                List<Models.ChatItem> chatItems = new ArrayList<>();
                try { chatItems = client.getChats(localAccountId, ""); } catch (Exception ignored) {}

                final List<Models.ChatItem> finalChats = chatItems;
                uiHandler.post(() -> {
                    snapshot = snap;
                    allTasks = tasks;
                    chats = finalChats;
                    if (selectedChat == null && !chats.isEmpty()) selectedChat = chats.get(0);
                    refreshTelemetryBar();
                    renderActiveTab();
                });
            } catch (Exception e) {
                uiHandler.post(() -> {
                    toast("连接节点失败: " + e.getMessage());
                    renderActiveTab();
                });
            }
        });
    }

    private void pollWorkspaceInBackground() {
        ioPool.execute(() -> {
            try {
                Models.WorkspaceSnapshot snap = client.getSnapshot(localAccountId);
                List<Models.TaskItem> tasks = client.getDownloads();
                uiHandler.post(() -> {
                    snapshot = snap;
                    allTasks = tasks;
                    refreshTelemetryBar();
                    if ("queue".equals(activeTab) || "completed".equals(activeTab)) {
                        populateTaskCards();
                    }
                });
            } catch (Exception ignored) {}
        });
    }

    private void refreshTelemetryBar() {
        int active = 0, done = 0;
        for (Models.TaskItem t : allTasks) {
            if ("completed".equals(t.status)) done++;
            else active++;
        }
        tabButtons[0].setText("下载(" + active + ")");
        tabButtons[1].setText("完成(" + done + ")");

        String disk = snapshot.diskFreeBytes > 0 ? (" · 剩余 " + Models.fmtBytes(snapshot.diskFreeBytes)) : "";
        speedStatusText.setText("⚡ " + Models.fmtSpeed(snapshot.totalSpeedBps) + " · " + active + " 进行中" + disk);

        String d = snapshot.selectedDirectory == null || snapshot.selectedDirectory.isEmpty() ? "默认目录" : snapshot.selectedDirectory;
        dirStatusText.setText("📁 " + d);
    }

    private void switchTab(String key) {
        activeTab = key;
        String[] keys = {"queue", "completed", "chats", "media", "settings"};
        for (int i = 0; i < keys.length; i++) {
            boolean on = keys[i].equals(key);
            tabButtons[i].setBackground(UiKit.roundRect(
                on ? UiKit.ACCENT_SOFT : UiKit.BG_ELEVATED,
                on ? UiKit.ACCENT : UiKit.BORDER, 8, this));
            tabButtons[i].setTextColor(on ? UiKit.ACCENT : UiKit.TEXT_PRI);
        }
        renderActiveTab();
    }

    private void renderActiveTab() {
        contentFrame.removeAllViews();
        switch (activeTab) {
            case "queue":
                contentFrame.addView(buildTasksTab(false));
                break;
            case "completed":
                contentFrame.addView(buildTasksTab(true));
                break;
            case "chats":
                contentFrame.addView(buildChatsTab());
                break;
            case "media":
                contentFrame.addView(buildMediaTab());
                break;
            case "settings":
                contentFrame.addView(buildInterconnectAndSettingsTab());
                break;
        }
    }

    // ═══════════════════ NODE SWITCHER & PAIRING DIALOGS ═══════════════════
    private void showNodeSwitcherDialog() {
        remoteNodes = nodeStore.loadRemoteNodes();
        List<Models.NodeProfile> all = new ArrayList<>();
        all.add(localProfile);
        all.addAll(remoteNodes);

        String[] items = new String[all.size() + 1];
        for (int i = 0; i < all.size(); i++) {
            Models.NodeProfile p = all.get(i);
            boolean cur = p.id.equals(client.profile.id);
            items[i] = (cur ? "✓ " : "   ") + p.badgeTitle() + (p.isLocal() ? "（独立下载到本机存储）" : ("  [" + p.baseUrl + "]"));
        }
        items[all.size()] = "➕ 关联新的远程节点（飞牛 NAS / Windows 电脑）…";

        new AlertDialog.Builder(this)
            .setTitle("切换当前操作的工作节点")
            .setItems(items, (d, which) -> {
                if (which == all.size()) {
                    showPairNewRemoteDialog();
                } else {
                    switchActiveNode(all.get(which));
                }
            })
            .show();
    }

    private void showPairNewRemoteDialog() {
        LinearLayout form = new LinearLayout(this);
        form.setOrientation(LinearLayout.VERTICAL);
        int p = UiKit.dp(this, 16);
        form.setPadding(p, p, p, p);
        form.setBackgroundColor(UiKit.BG_CARD);

        form.addView(UiKit.label(this, "在飞牛 fnOS 或 Windows 端打开 Teldeck「远程设备 → 生成配对码」获取 16 位一次性配对码。关联后本机与远程可随时切换。", 12.5f, UiKit.TEXT_SEC, false));

        EditText urlBox = UiKit.input(this, "地址，如 https://teldeck.example.com 或 192.168.1.50:18788", false);
        LinearLayout.LayoutParams mTop = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        mTop.topMargin = UiKit.dp(this, 10);
        urlBox.setLayoutParams(mTop);
        form.addView(urlBox);

        EditText codeBox = UiKit.input(this, "输入 5 分钟一次性配对码", false);
        codeBox.setLayoutParams(mTop);
        form.addView(codeBox);

        EditText nameBox = UiKit.input(this, "本手机名称", false);
        nameBox.setText(Build.MANUFACTURER + " " + Build.MODEL);
        nameBox.setLayoutParams(mTop);
        form.addView(nameBox);

        CheckBox trustTls = new CheckBox(this);
        trustTls.setText("信任局域网自签名 HTTPS 证书（飞牛内网推荐勾选）");
        trustTls.setTextColor(UiKit.TEXT_SEC);
        trustTls.setChecked(true);
        form.addView(trustTls);

        new AlertDialog.Builder(this)
            .setTitle("关联飞牛 NAS / Windows 节点")
            .setView(form)
            .setNegativeButton("取消", null)
            .setPositiveButton("立即关联", (d, w) -> {
                String url = urlBox.getText().toString().trim();
                String code = codeBox.getText().toString().trim();
                String name = nameBox.getText().toString().trim();
                boolean trust = trustTls.isChecked();
                if (url.isEmpty() || code.isEmpty()) {
                    toast("请填写远程地址与配对码");
                    return;
                }
                ioPool.execute(() -> {
                    try {
                        Models.NodeProfile created = TeldeckClient.claimRemoteNode(url, code, name.isEmpty() ? "Android" : name, trust);
                        uiHandler.post(() -> {
                            remoteNodes.add(created);
                            nodeStore.saveRemoteNodes(remoteNodes);
                            toast("已成功关联 " + created.name + "！");
                            switchActiveNode(created);
                        });
                    } catch (Exception e) {
                        uiHandler.post(() -> toast("关联失败: " + e.getMessage()));
                    }
                });
            })
            .show();
    }

    // ═══════════════════ TAB 1 & 2: QUEUE & COMPLETED ═══════════════════
    private View buildTasksTab(boolean completedMode) {
        ScrollView scroll = new ScrollView(this);
        LinearLayout wrap = new LinearLayout(this);
        wrap.setOrientation(LinearLayout.VERTICAL);
        int p = UiKit.dp(this, 12);
        wrap.setPadding(p, p, p, p);

        HorizontalScrollView barScroll = new HorizontalScrollView(this);
        barScroll.setHorizontalScrollBarEnabled(false);
        LinearLayout ops = UiKit.row(this);
        ops.setPadding(0, 0, 0, UiKit.dp(this, 10));

        if (!completedMode) {
            Button startAll = UiKit.button(this, "▶ 全部开始", "primary");
            startAll.setOnClickListener(v -> runAllTasksAction("start"));
            ops.addView(startAll);
            ops.addView(UiKit.hSpacer(this, 8));

            Button pauseAll = UiKit.button(this, "⏸ 全部暂停", "secondary");
            pauseAll.setOnClickListener(v -> runAllTasksAction("pause"));
            ops.addView(pauseAll);
            ops.addView(UiKit.hSpacer(this, 8));
        }

        Button dirBtn = UiKit.button(this, client.profile.isLocal() ? "📁 选手机保存目录" : "📁 选远程保存目录", "secondary");
        dirBtn.setOnClickListener(v -> showChangeDefaultDirectoryDialog());
        ops.addView(dirBtn);
        barScroll.addView(ops);
        wrap.addView(barScroll);

        taskListContainer = new LinearLayout(this);
        taskListContainer.setOrientation(LinearLayout.VERTICAL);
        wrap.addView(taskListContainer);
        scroll.addView(wrap);

        populateTaskCards();
        return scroll;
    }

    private void populateTaskCards() {
        if (taskListContainer == null) return;
        boolean completedMode = "completed".equals(activeTab);
        taskListContainer.removeAllViews();

        List<Models.TaskItem> shown = new ArrayList<>();
        for (Models.TaskItem t : allTasks) {
            if (completedMode == "completed".equals(t.status)) shown.add(t);
        }

        if (shown.isEmpty()) {
            LinearLayout empty = UiKit.card(this);
            empty.addView(UiKit.label(this,
                completedMode ? "当前节点暂无已完成文件。" : "当前队列为空。前往「对话」或「媒体」选择文件即可高速下载。",
                13.5f, UiKit.TEXT_SEC, false));
            taskListContainer.addView(empty);
            return;
        }

        for (Models.TaskItem t : shown) {
            LinearLayout card = UiKit.card(this);

            LinearLayout head = UiKit.row(this);
            int badgeColor = "completed".equals(t.status) ? UiKit.SUCCESS : ("running".equals(t.status) ? UiKit.ACCENT : UiKit.TEXT_SEC);
            TextView badge = UiKit.pill(this, Models.statusLabel(t.status), UiKit.BG_ELEVATED, badgeColor);
            head.addView(badge);
            head.addView(UiKit.hSpacer(this, 8));

            TextView title = UiKit.label(this, t.fileName, 14f, UiKit.TEXT_PRI, true);
            title.setLayoutParams(new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));
            title.setMaxLines(2);
            title.setEllipsize(TextUtils.TruncateAt.MIDDLE);
            head.addView(title);
            card.addView(head);

            ProgressBar pb = new ProgressBar(this, null, android.R.attr.progressBarStyleHorizontal);
            pb.setMax(100);
            pb.setProgress(t.progressPercent());
            LinearLayout.LayoutParams pbLp = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, UiKit.dp(this, 8));
            pbLp.topMargin = UiKit.dp(this, 8);
            pbLp.bottomMargin = UiKit.dp(this, 6);
            pb.setLayoutParams(pbLp);
            card.addView(pb);

            String meta = Models.fmtBytes(t.downloadedBytes) + " / " + Models.fmtBytes(t.expectedSize) + " (" + t.progressPercent() + "%)";
            if ("running".equals(t.status) && t.speedBps > 0) {
                meta += " · ⚡ " + Models.fmtSpeed(t.speedBps);
            }
            if (t.lastError != null && !t.lastError.isEmpty()) {
                meta += "\n⚠ " + t.lastError;
            }
            card.addView(UiKit.label(this, meta, 12f, UiKit.TEXT_SEC, false));

            LinearLayout acts = UiKit.row(this);
            acts.setPadding(0, UiKit.dp(this, 8), 0, 0);
            if (!"completed".equals(t.status)) {
                boolean runningLike = "running".equals(t.status) || "queued".equals(t.status) || "retry_wait".equals(t.status);
                Button toggle = UiKit.button(this, runningLike ? "⏸ 暂停" : "▶ 继续", runningLike ? "secondary" : "primary");
                toggle.setOnClickListener(v -> runSingleTaskAction(t.id, runningLike ? "pause" : ("failed".equals(t.status) ? "retry" : "resume")));
                acts.addView(toggle);
                acts.addView(UiKit.hSpacer(this, 8));

                Button prio = UiKit.button(this, "⬆ 置顶", "secondary");
                prio.setOnClickListener(v -> runBatchIdsAction(t.id, "prioritize", null));
                acts.addView(prio);
                acts.addView(UiKit.hSpacer(this, 8));
            }

            Button more = UiKit.button(this, "🗑 删除…", "danger");
            more.setOnClickListener(v -> showDeleteTaskDialog(t));
            acts.addView(more);
            card.addView(acts);

            taskListContainer.addView(card);
        }
    }

    private void runAllTasksAction(String action) {
        List<String> ids = new ArrayList<>();
        for (Models.TaskItem t : allTasks) {
            if (!"completed".equals(t.status)) ids.add(t.id);
        }
        if (ids.isEmpty()) return;
        ioPool.execute(() -> {
            try {
                client.batchAction(ids, action, null);
                pollWorkspaceInBackground();
            } catch (Exception e) {
                uiHandler.post(() -> toast(e.getMessage()));
            }
        });
    }

    private void runSingleTaskAction(String id, String action) {
        ioPool.execute(() -> {
            try {
                client.singleAction(id, action);
                pollWorkspaceInBackground();
            } catch (Exception e) {
                uiHandler.post(() -> toast(e.getMessage()));
            }
        });
    }

    private void runBatchIdsAction(String singleId, String action, Boolean deleteFiles) {
        List<String> ids = new ArrayList<>();
        ids.add(singleId);
        ioPool.execute(() -> {
            try {
                client.batchAction(ids, action, deleteFiles);
                pollWorkspaceInBackground();
            } catch (Exception e) {
                uiHandler.post(() -> toast(e.getMessage()));
            }
        });
    }

    private void showDeleteTaskDialog(Models.TaskItem task) {
        String[] options = {
            "仅移除任务记录（保留已下载文件）",
            "彻底删除任务并删除磁盘文件"
        };
        new AlertDialog.Builder(this)
            .setTitle("删除任务：" + task.fileName)
            .setItems(options, (d, which) -> runBatchIdsAction(task.id, "delete", which == 1))
            .setNegativeButton("取消", null)
            .show();
    }

    // ═══════════════════ TAB 3: CHATS & MESSAGES ═══════════════════
    private View buildChatsTab() {
        ScrollView scroll = new ScrollView(this);
        LinearLayout wrap = new LinearLayout(this);
        wrap.setOrientation(LinearLayout.VERTICAL);
        int p = UiKit.dp(this, 12);
        wrap.setPadding(p, p, p, p);

        LinearLayout bar = UiKit.row(this);
        EditText qBox = UiKit.input(this, "搜索频道、群组或私聊…", false);
        qBox.setLayoutParams(new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));
        bar.addView(qBox);
        bar.addView(UiKit.hSpacer(this, 8));

        Button filterBtn = UiKit.button(this, "查找", "secondary");
        bar.addView(filterBtn);
        bar.addView(UiKit.hSpacer(this, 6));

        Button syncBtn = UiKit.button(this, "🔄 同步", "primary");
        bar.addView(syncBtn);
        wrap.addView(bar);

        LinearLayout listBox = new LinearLayout(this);
        listBox.setOrientation(LinearLayout.VERTICAL);
        listBox.setPadding(0, UiKit.dp(this, 10), 0, 0);
        wrap.addView(listBox);

        Runnable renderChats = () -> {
            listBox.removeAllViews();
            if (chats.isEmpty()) {
                LinearLayout c = UiKit.card(this);
                c.addView(UiKit.label(this, "暂无会话。若当前是本机模式请先在「互联/设置」登录 Telegram；若已登录请点右上「同步」。", 13f, UiKit.TEXT_SEC, false));
                listBox.addView(c);
                return;
            }
            for (Models.ChatItem chat : chats) {
                LinearLayout card = UiKit.card(this);
                TextView t = UiKit.label(this, "[" + chat.kindLabel() + "] " + chat.title, 14.5f, UiKit.TEXT_PRI, true);
                card.addView(t);

                LinearLayout row = UiKit.row(this);
                row.setPadding(0, UiKit.dp(this, 8), 0, 0);
                Button viewMsgBtn = UiKit.button(this, "💬 查看最近消息", "secondary");
                viewMsgBtn.setOnClickListener(v -> showChatMessagesDialog(chat));
                row.addView(viewMsgBtn);
                row.addView(UiKit.hSpacer(this, 8));

                Button openMediaBtn = UiKit.button(this, "🖼 浏览全部媒体并下载", "primary");
                openMediaBtn.setOnClickListener(v -> {
                    selectedChat = chat;
                    ioPool.execute(() -> client.triggerChatMediaSync(localAccountId, chat.id));
                    switchTab("media");
                });
                row.addView(openMediaBtn);
                card.addView(row);
                listBox.addView(card);
            }
        };

        filterBtn.setOnClickListener(v -> ioPool.execute(() -> {
            try {
                List<Models.ChatItem> res = client.getChats(localAccountId, qBox.getText().toString());
                uiHandler.post(() -> { chats = res; renderChats.run(); });
            } catch (Exception e) { uiHandler.post(() -> toast(e.getMessage())); }
        }));

        syncBtn.setOnClickListener(v -> {
            toast("正在同步会话列表…");
            ioPool.execute(() -> {
                try {
                    client.syncChats(localAccountId);
                    List<Models.ChatItem> res = client.getChats(localAccountId, "");
                    uiHandler.post(() -> { chats = res; renderChats.run(); toast("同步完成，共 " + res.size() + " 个会话"); });
                } catch (Exception e) { uiHandler.post(() -> toast("同步失败: " + e.getMessage())); }
            });
        });

        renderChats.run();
        scroll.addView(wrap);
        return scroll;
    }

    private void showChatMessagesDialog(Models.ChatItem chat) {
        final Map<String, Models.MediaItem> convChecked = new LinkedHashMap<>();
        final boolean[] convMediaOnly = {false};
        final boolean[] convHideDl = {false};
        final List<Models.MessageItem> currentMsgs = new ArrayList<>();

        LinearLayout rootCol = new LinearLayout(this);
        rootCol.setOrientation(LinearLayout.VERTICAL);
        int p = UiKit.dp(this, 12);
        rootCol.setPadding(p, p, p, p);
        rootCol.setBackgroundColor(UiKit.BG_WINDOW);

        LinearLayout filterBar = UiKit.row(this);
        filterBar.setPadding(0, 0, 0, UiKit.dp(this, 6));
        CheckBox onlyMediaBox = new CheckBox(this);
        onlyMediaBox.setText("只看媒体");
        onlyMediaBox.setTextColor(UiKit.TEXT_PRI);
        filterBar.addView(onlyMediaBox);

        CheckBox hideDlBox = new CheckBox(this);
        hideDlBox.setText("过滤已下载");
        hideDlBox.setTextColor(UiKit.TEXT_PRI);
        filterBar.addView(hideDlBox);
        rootCol.addView(filterBar);

        LinearLayout actBar = UiKit.row(this);
        actBar.setPadding(0, 0, 0, UiKit.dp(this, 8));
        TextView selSummary = UiKit.label(this, "已选 0 个", 12f, UiKit.TEXT_SEC, true);
        selSummary.setLayoutParams(new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));
        actBar.addView(selSummary);

        Button checkPageBtn = UiKit.button(this, "全选未下载", "secondary");
        actBar.addView(checkPageBtn);
        actBar.addView(UiKit.hSpacer(this, 6));

        Button batchDlBtn = UiKit.button(this, "⬇ 批量下载", "primary");
        actBar.addView(batchDlBtn);
        rootCol.addView(actBar);

        ScrollView sv = new ScrollView(this);
        sv.setLayoutParams(new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, UiKit.dp(this, 420)));
        LinearLayout col = new LinearLayout(this);
        col.setOrientation(LinearLayout.VERTICAL);
        sv.addView(col);
        rootCol.addView(sv);

        final AlertDialog[] dlgRef = new AlertDialog[1];

        Runnable renderMessages = () -> {
            col.removeAllViews();
            selSummary.setText("已选 " + convChecked.size() + " 个");
            if (currentMsgs.isEmpty()) {
                col.addView(UiKit.label(this, "当前筛选条件下暂无匹配消息。", 13f, UiKit.TEXT_SEC, false));
                return;
            }
            for (Models.MessageItem m : currentMsgs) {
                LinearLayout c = UiKit.card(this);
                c.addView(UiKit.label(this, "#" + m.id + " " + m.sender, 11.5f, UiKit.TEXT_MUTED, false));
                if (!m.text.isEmpty()) {
                    c.addView(UiKit.label(this, m.text, 13.5f, UiKit.TEXT_PRI, false));
                }
                if (m.hasMedia || !m.mediaName.isEmpty()) {
                    Models.MediaItem mi = new Models.MediaItem();
                    mi.chatId = chat.id;
                    mi.messageId = m.id;
                    mi.fileName = m.mediaName;
                    mi.mediaType = m.mediaType;
                    mi.size = m.mediaSize;
                    mi.downloaded = m.mediaDownloaded;
                    final String key = mi.uniqueKey();

                    LinearLayout mRow = UiKit.row(this);
                    mRow.setPadding(0, UiKit.dp(this, 6), 0, 0);
                    CheckBox cb = new CheckBox(this);
                    cb.setChecked(convChecked.containsKey(key));
                    cb.setOnCheckedChangeListener((btn, isChecked) -> {
                        if (isChecked) convChecked.put(key, mi);
                        else convChecked.remove(key);
                        selSummary.setText("已选 " + convChecked.size() + " 个");
                    });
                    mRow.addView(cb);

                    String desc = mi.displayName() + " (" + Models.fmtBytes(m.mediaSize) + ")" + (m.mediaDownloaded ? " · ✓已下载" : "");
                    TextView mLbl = UiKit.label(this, desc, 12.5f, m.mediaDownloaded ? UiKit.SUCCESS : UiKit.ACCENT, true);
                    mLbl.setLayoutParams(new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));
                    mRow.addView(mLbl);

                    Button dl = UiKit.button(this, "⬇", "primary");
                    dl.setOnClickListener(v -> {
                        List<Models.MediaItem> one = new ArrayList<>();
                        one.add(mi);
                        if (dlgRef[0] != null) dlgRef[0].dismiss();
                        showNewDownloadDialog(chat.id, one);
                    });
                    mRow.addView(dl);
                    c.addView(mRow);
                }
                col.addView(c);
            }
        };

        Runnable reloadMessages = () -> {
            col.removeAllViews();
            col.addView(UiKit.label(this, "正在加载消息…", 13f, UiKit.TEXT_SEC, false));
            ioPool.execute(() -> {
                client.triggerChatMediaSync(localAccountId, chat.id);
                try {
                    List<Models.MessageItem> msgs = client.getMessages(localAccountId, chat.id, convMediaOnly[0], convHideDl[0], "");
                    uiHandler.post(() -> {
                        currentMsgs.clear();
                        currentMsgs.addAll(msgs);
                        renderMessages.run();
                    });
                } catch (Exception e) {
                    uiHandler.post(() -> toast("加载消息失败: " + e.getMessage()));
                }
            });
        };

        onlyMediaBox.setOnCheckedChangeListener((b, chk) -> { convMediaOnly[0] = chk; reloadMessages.run(); });
        hideDlBox.setOnCheckedChangeListener((b, chk) -> { convHideDl[0] = chk; reloadMessages.run(); });
        checkPageBtn.setOnClickListener(v -> {
            for (Models.MessageItem m : currentMsgs) {
                if ((!m.hasMedia && m.mediaName.isEmpty()) || m.mediaDownloaded) continue;
                Models.MediaItem mi = new Models.MediaItem();
                mi.chatId = chat.id;
                mi.messageId = m.id;
                mi.fileName = m.mediaName;
                mi.mediaType = m.mediaType;
                mi.size = m.mediaSize;
                convChecked.put(mi.uniqueKey(), mi);
            }
            renderMessages.run();
        });
        batchDlBtn.setOnClickListener(v -> {
            if (convChecked.isEmpty()) {
                toast("请先勾选要下载的消息文件");
                return;
            }
            List<Models.MediaItem> chosen = new ArrayList<>(convChecked.values());
            if (dlgRef[0] != null) dlgRef[0].dismiss();
            showNewDownloadDialog(chat.id, chosen);
        });

        dlgRef[0] = new AlertDialog.Builder(this)
            .setTitle(chat.title)
            .setView(rootCol)
            .setPositiveButton("去媒体检索跨群选", (d, w) -> {
                selectedChat = chat;
                mediaAllChats = false;
                mediaCheckedChatIds.clear();
                mediaCheckedChatIds.add(chat.id);
                switchTab("media");
            })
            .setNegativeButton("关闭", null)
            .show();

        reloadMessages.run();
    }

    // ═══════════════════ TAB 4: MEDIA SEARCH & BATCH DOWNLOAD ═══════════════════
    private String getMediaChatButtonLabel() {
        if (mediaAllChats) return "💬 对话：全部对话 (" + chats.size() + ") ▾";
        if (mediaCheckedChatIds.size() == 1) {
            long cid = mediaCheckedChatIds.iterator().next();
            for (Models.ChatItem c : chats) {
                if (c.id == cid) return "💬 对话：" + c.title + " ▾";
            }
            return "💬 对话：#" + cid + " ▾";
        }
        if (mediaCheckedChatIds.size() > 1) return "💬 对话：已勾选 " + mediaCheckedChatIds.size() + " 个对话 ▾";
        return "💬 点击勾选要检索的对话 ▾";
    }

    private View buildMediaTab() {
        ScrollView scroll = new ScrollView(this);
        LinearLayout wrap = new LinearLayout(this);
        wrap.setOrientation(LinearLayout.VERTICAL);
        int p = UiKit.dp(this, 12);
        wrap.setPadding(p, p, p, p);

        if (!mediaAllChats && mediaCheckedChatIds.isEmpty()) {
            if (selectedChat != null) mediaCheckedChatIds.add(selectedChat.id);
            else if (!chats.isEmpty()) mediaAllChats = true;
        }

        // Multi-Select Conversation Picker Button
        Button chatPickBtn = UiKit.button(this, getMediaChatButtonLabel(), "active");
        wrap.addView(chatPickBtn);

        LinearLayout filterRow = UiKit.row(this);
        filterRow.setPadding(0, UiKit.dp(this, 8), 0, UiKit.dp(this, 4));
        EditText qBox = UiKit.input(this, "搜索媒体文件名或描述…", false);
        qBox.setLayoutParams(new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));
        filterRow.addView(qBox);
        filterRow.addView(UiKit.hSpacer(this, 6));

        Spinner typeSpinner = new Spinner(this);
        String[] typeLabels = {"全部", "视频", "图片", "文档", "音频"};
        String[] typeValues = {"all", "video", "photo", "document", "audio"};
        typeSpinner.setAdapter(new ArrayAdapter<>(this, android.R.layout.simple_spinner_dropdown_item, typeLabels));
        filterRow.addView(typeSpinner);
        filterRow.addView(UiKit.hSpacer(this, 6));

        Button searchBtn = UiKit.button(this, "搜索", "primary");
        filterRow.addView(searchBtn);
        wrap.addView(filterRow);

        // Hide Downloaded + Batch Bar
        LinearLayout optRow = UiKit.row(this);
        optRow.setPadding(0, 0, 0, UiKit.dp(this, 6));
        CheckBox hideDlChk = new CheckBox(this);
        hideDlChk.setText("过滤已下载");
        hideDlChk.setTextColor(UiKit.TEXT_PRI);
        hideDlChk.setChecked(mediaHideDownloaded);
        optRow.addView(hideDlChk);

        TextView countLabel = UiKit.label(this, "  ·  已选 0 个", 12.5f, UiKit.TEXT_SEC, true);
        countLabel.setLayoutParams(new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));
        optRow.addView(countLabel);
        wrap.addView(optRow);

        LinearLayout batchRow = UiKit.row(this);
        batchRow.setPadding(0, 0, 0, UiKit.dp(this, 8));
        Button selUndlBtn = UiKit.button(this, "全选未下载", "secondary");
        batchRow.addView(selUndlBtn);
        batchRow.addView(UiKit.hSpacer(this, 6));

        Button clearSelBtn = UiKit.button(this, "清空", "secondary");
        batchRow.addView(clearSelBtn);
        batchRow.addView(UiKit.hSpacer(this, 6));

        Button batchDlBtn = UiKit.button(this, "⬇ 批量下载所选…", "primary");
        batchDlBtn.setLayoutParams(new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));
        batchRow.addView(batchDlBtn);
        wrap.addView(batchRow);

        LinearLayout mediaRows = new LinearLayout(this);
        mediaRows.setOrientation(LinearLayout.VERTICAL);
        wrap.addView(mediaRows);

        Runnable renderMedia = () -> {
            mediaRows.removeAllViews();
            boolean showChatBadge = mediaAllChats || mediaCheckedChatIds.size() > 1;
            countLabel.setText("  ·  共 " + mediaTotal + " 项 · 已选 " + checkedMediaMap.size() + " 个");
            if (mediaList.isEmpty()) {
                LinearLayout c = UiKit.card(this);
                c.addView(UiKit.label(this, "当前筛选暂无匹配媒体（首次进入会话后台自动同步索引，稍等几秒点搜索刷新）。", 13f, UiKit.TEXT_SEC, false));
                mediaRows.addView(c);
                return;
            }
            for (Models.MediaItem item : mediaList) {
                LinearLayout card = UiKit.card(this);
                LinearLayout row = UiKit.row(this);
                final String key = item.uniqueKey();

                CheckBox cb = new CheckBox(this);
                cb.setChecked(checkedMediaMap.containsKey(key));
                cb.setOnCheckedChangeListener((btn, isChecked) -> {
                    if (isChecked) checkedMediaMap.put(key, item);
                    else checkedMediaMap.remove(key);
                    countLabel.setText("  ·  共 " + mediaTotal + " 项 · 已选 " + checkedMediaMap.size() + " 个");
                });
                row.addView(cb);

                LinearLayout info = new LinearLayout(this);
                info.setOrientation(LinearLayout.VERTICAL);
                info.setLayoutParams(new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));
                info.addView(UiKit.label(this, item.displayName(), 13.5f, UiKit.TEXT_PRI, true));
                String chatTag = "";
                if (showChatBadge && item.chatTitle != null && !item.chatTitle.isEmpty()) {
                    chatTag = "💬 " + item.chatTitle + " · ";
                }
                String sub = chatTag + item.mediaType.toUpperCase() + " · " + Models.fmtBytes(item.size) + (item.downloaded ? " · ✓已下载" : "");
                info.addView(UiKit.label(this, sub, 11.5f, item.downloaded ? UiKit.SUCCESS : UiKit.TEXT_SEC, false));
                row.addView(info);

                Button dl = UiKit.button(this, "⬇ 下载", "primary");
                dl.setOnClickListener(v -> {
                    List<Models.MediaItem> single = new ArrayList<>();
                    single.add(item);
                    showNewDownloadDialog(item.chatId, single);
                });
                row.addView(dl);
                card.addView(row);
                mediaRows.addView(card);
            }
        };

        Runnable loadMediaFromServer = () -> {
            if (!mediaAllChats && mediaCheckedChatIds.isEmpty()) return;
            String q = qBox.getText().toString();
            String tp = typeValues[Math.max(0, typeSpinner.getSelectedItemPosition())];
            String dlFilter = mediaHideDownloaded ? "false" : "";
            List<Long> chatFilter = mediaAllChats ? null : new ArrayList<>(mediaCheckedChatIds);
            ioPool.execute(() -> {
                try {
                    int[] totalHolder = new int[1];
                    List<Models.MediaItem> res = client.getMediaMulti(localAccountId, chatFilter, q, tp, dlFilter, 0, 80, totalHolder);
                    uiHandler.post(() -> {
                        mediaList = res;
                        mediaTotal = totalHolder[0];
                        renderMedia.run();
                    });
                } catch (Exception e) {
                    uiHandler.post(() -> toast("检索媒体失败: " + e.getMessage()));
                }
            });
        };

        hideDlChk.setOnCheckedChangeListener((b, chk) -> {
            mediaHideDownloaded = chk;
            loadMediaFromServer.run();
        });

        chatPickBtn.setOnClickListener(v -> {
            if (chats.isEmpty()) {
                toast("请先在「对话」页同步会话列表");
                return;
            }
            String[] names = new String[chats.size()];
            boolean[] checked = new boolean[chats.size()];
            for (int i = 0; i < chats.size(); i++) {
                Models.ChatItem c = chats.get(i);
                names[i] = "[" + c.kindLabel() + "] " + c.title;
                checked[i] = mediaAllChats || mediaCheckedChatIds.contains(c.id);
            }
            new AlertDialog.Builder(this)
                .setTitle("勾选要检索的对话（可多选）")
                .setMultiChoiceItems(names, checked, (d, which, isChecked) -> checked[which] = isChecked)
                .setNeutralButton("全选全部对话", (d, w) -> {
                    mediaAllChats = true;
                    mediaCheckedChatIds.clear();
                    chatPickBtn.setText(getMediaChatButtonLabel());
                    for (int i = 0; i < Math.min(3, chats.size()); i++) {
                        final long cid = chats.get(i).id;
                        ioPool.execute(() -> client.triggerChatMediaSync(localAccountId, cid));
                    }
                    loadMediaFromServer.run();
                })
                .setNegativeButton("取消", null)
                .setPositiveButton("确定检索", (d, w) -> {
                    mediaCheckedChatIds.clear();
                    for (int i = 0; i < chats.size(); i++) {
                        if (checked[i]) mediaCheckedChatIds.add(chats.get(i).id);
                    }
                    if (mediaCheckedChatIds.isEmpty()) {
                        toast("请至少勾选 1 个对话，或点「全选全部对话」");
                        return;
                    }
                    mediaAllChats = (chats.size() > 1 && mediaCheckedChatIds.size() == chats.size());
                    if (mediaCheckedChatIds.size() == 1) {
                        long onlyId = mediaCheckedChatIds.iterator().next();
                        for (Models.ChatItem c : chats) if (c.id == onlyId) selectedChat = c;
                    }
                    chatPickBtn.setText(getMediaChatButtonLabel());
                    int synced = 0;
                    for (Long cid : mediaCheckedChatIds) {
                        if (synced++ >= 5) break;
                        final long targetId = cid;
                        ioPool.execute(() -> client.triggerChatMediaSync(localAccountId, targetId));
                    }
                    loadMediaFromServer.run();
                })
                .show();
        });

        searchBtn.setOnClickListener(v -> loadMediaFromServer.run());
        selUndlBtn.setOnClickListener(v -> {
            for (Models.MediaItem m : mediaList) {
                if (!m.downloaded) checkedMediaMap.put(m.uniqueKey(), m);
            }
            renderMedia.run();
        });
        clearSelBtn.setOnClickListener(v -> {
            checkedMediaMap.clear();
            renderMedia.run();
        });
        batchDlBtn.setOnClickListener(v -> {
            if (checkedMediaMap.isEmpty()) {
                toast("请先勾选要下载的媒体文件");
                return;
            }
            List<Models.MediaItem> chosen = new ArrayList<>(checkedMediaMap.values());
            long fallbackChat = chosen.get(0).chatId != 0L ? chosen.get(0).chatId : (selectedChat != null ? selectedChat.id : 0L);
            showNewDownloadDialog(fallbackChat, chosen);
        });

        loadMediaFromServer.run();
        scroll.addView(wrap);
        return scroll;
    }

    // ═══════════════════ NEW DOWNLOAD & DIRECTORY PICKER DIALOGS ═══════════════════
    private void showNewDownloadDialog(long chatId, List<Models.MediaItem> items) {
        boolean isLocal = client.profile.isLocal();
        LinearLayout form = new LinearLayout(this);
        form.setOrientation(LinearLayout.VERTICAL);
        int p = UiKit.dp(this, 16);
        form.setPadding(p, p, p, p);
        form.setBackgroundColor(UiKit.BG_CARD);

        long totalSize = 0;
        for (Models.MediaItem m : items) totalSize += m.size;
        form.addView(UiKit.label(this,
            (isLocal ? "📱 下载到手机本地存储" : ("🌐 直接下发到远程节点 [" + client.profile.name + "]"))
            + " · 共 " + items.size() + " 个文件 (" + Models.fmtBytes(totalSize) + ")",
            13f, isLocal ? UiKit.ACCENT : UiKit.SUCCESS, true));

        final EditText renameBox = items.size() == 1 ? UiKit.input(this, "文件名", false) : null;
        if (renameBox != null) {
            renameBox.setText(items.get(0).displayName());
            LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
            lp.topMargin = UiKit.dp(this, 10);
            renameBox.setLayoutParams(lp);
            form.addView(renameBox);
        }

        String defaultDir = isLocal
            ? nodeStore.getLocalSaveDir(LocalEngineService.defaultLocalDownloadDir(this).getAbsolutePath())
            : (snapshot.selectedDirectory == null ? "" : snapshot.selectedDirectory);

        EditText folderBox = UiKit.input(this, isLocal ? "手机本地完整文件夹路径（支持任意可写目录）" : "远程节点相对子目录（留空为默认根目录）", false);
        folderBox.setText(defaultDir);
        LinearLayout.LayoutParams fLp = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        fLp.topMargin = UiKit.dp(this, 10);
        folderBox.setLayoutParams(fLp);
        form.addView(folderBox);

        Button browseBtn = UiKit.button(this, isLocal ? "📁 浏览/新建手机文件夹…" : "📁 浏览/新建远程子目录…", "secondary");
        browseBtn.setOnClickListener(v -> showDirectoryBrowserDialog(folderBox.getText().toString(), chosen -> folderBox.setText(chosen)));
        form.addView(browseBtn);

        CheckBox saveDef = new CheckBox(this);
        saveDef.setText("同时设为默认下载目录");
        saveDef.setTextColor(UiKit.TEXT_SEC);
        form.addView(saveDef);

        CheckBox flatChk = new CheckBox(this);
        flatChk.setText("直接存到该目录（不按会话建子文件夹）");
        flatChk.setTextColor(UiKit.TEXT_SEC);
        flatChk.setChecked(true);
        form.addView(flatChk);

        CheckBox prioChk = new CheckBox(this);
        prioChk.setText("优先插队下载");
        prioChk.setTextColor(UiKit.TEXT_SEC);
        form.addView(prioChk);

        new AlertDialog.Builder(this)
            .setTitle(items.size() == 1 ? "新建下载任务" : ("批量新建下载 (" + items.size() + ")"))
            .setView(form)
            .setNegativeButton("取消", null)
            .setPositiveButton("立即下载", (d, w) -> {
                String folder = folderBox.getText().toString().trim();
                String customName = renameBox == null ? null : renameBox.getText().toString().trim();
                boolean def = saveDef.isChecked();
                boolean flat = flatChk.isChecked();
                boolean prio = prioChk.isChecked();
                ioPool.execute(() -> {
                    try {
                        int created = client.enqueueDownloads(localAccountId, chatId, items, folder, def, customName, flat, prio);
                        if (isLocal && def && !folder.isEmpty()) nodeStore.setLocalSaveDir(folder);
                        uiHandler.post(() -> {
                            for (Models.MediaItem m : items) checkedMediaMap.remove(m.uniqueKey());
                            toast("已添加 " + created + " 个下载任务！");
                            switchTab("queue");
                            pollWorkspaceInBackground();
                        });
                    } catch (Exception e) {
                        uiHandler.post(() -> toast("添加下载失败: " + e.getMessage()));
                    }
                });
            })
            .show();
    }

    private interface FolderPickCallback {
        void onPicked(String path);
    }

    private void showDirectoryBrowserDialog(String initialPath, FolderPickCallback callback) {
        final boolean isLocal = client.profile.isLocal();
        final String baseRoot = isLocal
            ? LocalEngineService.defaultLocalDownloadDir(this).getParentFile() != null
                ? LocalEngineService.defaultLocalDownloadDir(this).getParentFile().getAbsolutePath()
                : LocalEngineService.defaultLocalDownloadDir(this).getAbsolutePath()
            : "";
        final String startRel = isLocal ? "" : (initialPath == null ? "" : initialPath);

        ioPool.execute(() -> {
            try {
                if (isLocal) {
                    client.selectArbitraryLocalDirectory(baseRoot);
                }
                List<Models.DirEntry> entries = client.getDirectoryChildren(baseRoot, startRel);
                uiHandler.post(() -> {
                    List<String> labels = new ArrayList<>();
                    labels.add("✓ 使用当前位置：" + (isLocal ? baseRoot : (startRel.isEmpty() ? "/ (远程默认根)" : startRel)));
                    if (!startRel.isEmpty()) labels.add("↑ 返回上一级目录");
                    labels.add("➕ 在当前位置新建子文件夹…");
                    for (Models.DirEntry e : entries) labels.add("📁 " + e.name);

                    new AlertDialog.Builder(this)
                        .setTitle(isLocal ? "选择手机本地文件夹" : ("选择远程目录 · " + client.profile.name))
                        .setItems(labels.toArray(new String[0]), (d, which) -> {
                            int offset = 2 + (startRel.isEmpty() ? 0 : 1);
                            if (which == 0) {
                                callback.onPicked(isLocal ? baseRoot : startRel);
                            } else if (!startRel.isEmpty() && which == 1) {
                                int slash = startRel.lastIndexOf('/');
                                showDirectoryBrowserDialog(slash < 0 ? "" : startRel.substring(0, slash), callback);
                            } else if (which == offset - 1) {
                                EditText nameInput = UiKit.input(this, "输入新建文件夹名称", false);
                                new AlertDialog.Builder(this)
                                    .setTitle("新建子文件夹")
                                    .setView(nameInput)
                                    .setNegativeButton("取消", null)
                                    .setPositiveButton("创建", (d2, w2) -> {
                                        String n = nameInput.getText().toString().trim();
                                        if (n.isEmpty()) return;
                                        String nextRel = startRel.isEmpty() ? n : (startRel + "/" + n);
                                        ioPool.execute(() -> {
                                            try {
                                                client.createSubdirectory(baseRoot, nextRel);
                                                uiHandler.post(() -> {
                                                    if (isLocal) callback.onPicked(new File(baseRoot, nextRel).getAbsolutePath());
                                                    else showDirectoryBrowserDialog(nextRel, callback);
                                                });
                                            } catch (Exception ex) {
                                                uiHandler.post(() -> toast("新建目录失败: " + ex.getMessage()));
                                            }
                                        });
                                    })
                                    .show();
                            } else {
                                Models.DirEntry chosen = entries.get(which - offset);
                                if (isLocal) {
                                    callback.onPicked(new File(baseRoot, chosen.path).getAbsolutePath());
                                } else {
                                    showDirectoryBrowserDialog(chosen.path, callback);
                                }
                            }
                        })
                        .show();
                });
            } catch (Exception e) {
                uiHandler.post(() -> toast("读取目录列表失败: " + e.getMessage()));
            }
        });
    }

    private void showChangeDefaultDirectoryDialog() {
        boolean isLocal = client.profile.isLocal();
        EditText pathBox = UiKit.input(this, isLocal ? "输入或选择手机保存目录完整路径" : "远程节点相对子目录", false);
        pathBox.setText(isLocal
            ? nodeStore.getLocalSaveDir(LocalEngineService.defaultLocalDownloadDir(this).getAbsolutePath())
            : (snapshot.selectedDirectory == null ? "" : snapshot.selectedDirectory));

        LinearLayout box = new LinearLayout(this);
        box.setOrientation(LinearLayout.VERTICAL);
        int p = UiKit.dp(this, 16);
        box.setPadding(p, p, p, p);
        box.setBackgroundColor(UiKit.BG_CARD);
        box.addView(pathBox);

        Button pick = UiKit.button(this, "📁 浏览目录树 / 新建文件夹…", "secondary");
        pick.setOnClickListener(v -> showDirectoryBrowserDialog(pathBox.getText().toString(), pathBox::setText));
        box.addView(pick);

        new AlertDialog.Builder(this)
            .setTitle(isLocal ? "设置手机本机默认下载目录" : ("设置远程 [" + client.profile.name + "] 默认目录"))
            .setView(box)
            .setNegativeButton("取消", null)
            .setPositiveButton("保存生效", (d, w) -> {
                String target = pathBox.getText().toString().trim();
                ioPool.execute(() -> {
                    try {
                        if (isLocal) {
                            client.selectArbitraryLocalDirectory(target);
                            nodeStore.setLocalSaveDir(target);
                        } else {
                            client.selectRemoteSubdirectory(target);
                        }
                        uiHandler.post(() -> {
                            toast("默认下载目录已更新！");
                            pollWorkspaceInBackground();
                        });
                    } catch (Exception e) {
                        uiHandler.post(() -> toast("切换目录失败: " + e.getMessage()));
                    }
                });
            })
            .show();
    }

    // ═══════════════════ TAB 5: INTERCONNECT & SETTINGS ═══════════════════
    private View buildInterconnectAndSettingsTab() {
        ScrollView scroll = new ScrollView(this);
        LinearLayout wrap = new LinearLayout(this);
        wrap.setOrientation(LinearLayout.VERTICAL);
        int p = UiKit.dp(this, 12);
        wrap.setPadding(p, p, p, p);

        // 1. Multi-Node Switcher & Pairing Card
        LinearLayout nodeCard = UiKit.card(this);
        nodeCard.addView(UiKit.label(this, "🔗 工作节点管理（本机与飞牛/Windows 随时自由切换）", 15f, UiKit.TEXT_PRI, true));

        List<Models.NodeProfile> all = new ArrayList<>();
        all.add(localProfile);
        remoteNodes = nodeStore.loadRemoteNodes();
        all.addAll(remoteNodes);

        for (Models.NodeProfile n : all) {
            boolean active = n.id.equals(client.profile.id);
            LinearLayout row = UiKit.row(this);
            row.setPadding(0, UiKit.dp(this, 8), 0, 0);

            TextView nameTv = UiKit.label(this, n.badgeTitle() + (n.isLocal() ? " (手机存储)" : ("\n" + n.baseUrl)), 13f, active ? UiKit.SUCCESS : UiKit.TEXT_PRI, active);
            nameTv.setLayoutParams(new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));
            row.addView(nameTv);

            Button useBtn = UiKit.button(this, active ? "✓ 使用中" : "切换", active ? "remote" : "primary");
            useBtn.setOnClickListener(v -> switchActiveNode(n));
            row.addView(useBtn);

            if (!n.isLocal()) {
                row.addView(UiKit.hSpacer(this, 6));
                Button delBtn = UiKit.button(this, "解绑", "danger");
                delBtn.setOnClickListener(v -> {
                    remoteNodes.removeIf(item -> item.id.equals(n.id));
                    nodeStore.saveRemoteNodes(remoteNodes);
                    if (client.profile.id.equals(n.id)) switchActiveNode(localProfile);
                    else renderActiveTab();
                });
                row.addView(delBtn);
            }
            nodeCard.addView(row);
        }

        Button addRemoteBtn = UiKit.button(this, "➕ 关联飞牛 NAS / Windows 远程节点", "primary");
        LinearLayout.LayoutParams addLp = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        addLp.topMargin = UiKit.dp(this, 12);
        addRemoteBtn.setLayoutParams(addLp);
        addRemoteBtn.setOnClickListener(v -> showPairNewRemoteDialog());
        nodeCard.addView(addRemoteBtn);
        wrap.addView(nodeCard);

        // 2. Download Speed & Concurrency Tuning (Works on BOTH Local & Remote!)
        LinearLayout tuneCard = UiKit.card(this);
        tuneCard.addView(UiKit.label(this, "⚡ 下载并发与限速（作用于：" + client.profile.badgeTitle() + "）", 15f, UiKit.TEXT_PRI, true));

        EditText concBox = UiKit.input(this, "同时下载文件数 (1-8)", false);
        concBox.setText(String.valueOf(snapshot.maxConcurrent));
        concBox.setLayoutParams(addLp);
        tuneCard.addView(concBox);

        EditText parBox = UiKit.input(this, "单文件并行分片连接数 (1-16)", false);
        parBox.setText(String.valueOf(snapshot.parallel));
        parBox.setLayoutParams(addLp);
        tuneCard.addView(parBox);

        EditText limBox = UiKit.input(this, "全局限速 MiB/s (0 为不限速)", false);
        limBox.setText(snapshot.globalSpeedLimit > 0 ? String.valueOf(snapshot.globalSpeedLimit / 1048576L) : "0");
        limBox.setLayoutParams(addLp);
        tuneCard.addView(limBox);

        Button saveTuneBtn = UiKit.button(this, "保存下载调优参数", "primary");
        saveTuneBtn.setLayoutParams(addLp);
        saveTuneBtn.setOnClickListener(v -> ioPool.execute(() -> {
            try {
                int c = Integer.parseInt(concBox.getText().toString().trim());
                int par = Integer.parseInt(parBox.getText().toString().trim());
                double mb = Double.parseDouble(limBox.getText().toString().trim());
                client.saveDownloadSettings(Math.max(1, Math.min(8, c)), Math.max(1, Math.min(16, par)), mb <= 0 ? 0L : (long) (mb * 1048576));
                uiHandler.post(() -> { toast("下载性能设置已生效"); pollWorkspaceInBackground(); });
            } catch (Exception e) { uiHandler.post(() -> toast("保存失败: " + e.getMessage())); }
        }));
        tuneCard.addView(saveTuneBtn);
        wrap.addView(tuneCard);

        // 3. Local Phone Engine Proxy & Telegram Account Login (only needed when using phone local mode!)
        if (!client.profile.isLocal()) {
            LinearLayout tip = UiKit.card(this);
            tip.addView(UiKit.label(this, "提示：您当前正在直接操作远程节点 [" + client.profile.name + "]，复用该主机上的 Telegram 账号与代理。如需配置手机本机独立登录与代理，请在上方切回「📱 本机」。", 12.5f, UiKit.TEXT_SEC, false));
            wrap.addView(tip);
            scroll.addView(wrap);
            return scroll;
        }

        // Local Proxy Card
        LinearLayout pxCard = UiKit.card(this);
        pxCard.addView(UiKit.label(this, "🌐 手机本机应用代理 (SOCKS5 / HTTP)", 15f, UiKit.TEXT_PRI, true));
        EditText pxUrl = UiKit.input(this, "如 socks5://127.0.0.1:1080 或 http://127.0.0.1:7890", false);
        pxUrl.setLayoutParams(addLp);
        pxCard.addView(pxUrl);

        LinearLayout pxBtns = UiKit.row(this);
        pxBtns.setPadding(0, UiKit.dp(this, 8), 0, 0);
        Button addPxBtn = UiKit.button(this, "保存并启用代理", "primary");
        Button directPxBtn = UiKit.button(this, "切回直连", "secondary");
        pxBtns.addView(addPxBtn);
        pxBtns.addView(UiKit.hSpacer(this, 8));
        pxBtns.addView(directPxBtn);
        pxCard.addView(pxBtns);

        addPxBtn.setOnClickListener(v -> {
            String u = pxUrl.getText().toString().trim();
            if (u.isEmpty()) return;
            ioPool.execute(() -> {
                try {
                    Models.ProxyItem created = client.addLocalProxy("手机代理", u);
                    if (created.id != null && !created.id.isEmpty()) {
                        client.connectLocalProxy(created.id);
                    }
                    uiHandler.post(() -> toast("本机代理已保存并启用"));
                } catch (Exception e) { uiHandler.post(() -> toast("代理设置失败: " + e.getMessage())); }
            });
        });
        directPxBtn.setOnClickListener(v -> ioPool.execute(() -> {
            try { client.disconnectLocalProxy(); uiHandler.post(() -> toast("已切换为直连模式")); }
            catch (Exception e) { uiHandler.post(() -> toast(e.getMessage())); }
        }));
        wrap.addView(pxCard);

        // Local Telegram Account Login Card (Zero-Config Built-In API + Optional Custom Override)
        LinearLayout accCard = UiKit.card(this);
        accCard.addView(UiKit.label(this, "🔑 手机本机 Telegram 账号登录（免申请凭据）", 15f, UiKit.TEXT_PRI, true));

        TextView loginHint = UiKit.label(this,
            "无需去网站申请 API ID / Hash！在手机上推荐直接输入手机号收验证码一键登录，也可生成二维码用另一台已登录设备扫码。",
            12.5f, UiKit.TEXT_SEC, false);
        loginHint.setLayoutParams(addLp);
        accCard.addView(loginHint);

        // 1. Zero-Config Phone + Code + 2FA Login (Best UX on single mobile device)
        EditText phoneBox = UiKit.input(this, "国际格式手机号 (如 +8613800000000)", false);
        phoneBox.setLayoutParams(addLp);
        accCard.addView(phoneBox);

        Button sendSmsBtn = UiKit.button(this, "📞 一键发送登录验证码（免填凭据）", "primary");
        sendSmsBtn.setLayoutParams(addLp);
        accCard.addView(sendSmsBtn);

        EditText codeBox = UiKit.input(this, "输入收到的 Telegram 验证码", false);
        codeBox.setLayoutParams(addLp);
        accCard.addView(codeBox);

        EditText pwd2faBox = UiKit.input(this, "两步验证密码（如开启了 2FA，否则留空）", true);
        pwd2faBox.setLayoutParams(addLp);
        accCard.addView(pwd2faBox);

        Button verifyBtn = UiKit.button(this, "✓ 提交验证码完成登录", "primary");
        verifyBtn.setLayoutParams(addLp);
        accCard.addView(verifyBtn);

        // 2. 1-Click QR Code Login (For scanning with another device)
        ImageView qrImg = new ImageView(this);
        LinearLayout.LayoutParams qrLp = new LinearLayout.LayoutParams(UiKit.dp(this, 220), UiKit.dp(this, 220));
        qrLp.topMargin = UiKit.dp(this, 10);
        qrLp.gravity = Gravity.CENTER_HORIZONTAL;
        qrImg.setLayoutParams(qrLp);
        qrImg.setBackgroundColor(0xFFFFFFFF);
        int qp = UiKit.dp(this, 8);
        qrImg.setPadding(qp, qp, qp, qp);
        qrImg.setVisibility(View.GONE);
        accCard.addView(qrImg);

        Button oneClickQrBtn = UiKit.button(this, "📱 或生成二维码（用另一台设备扫码登录）", "secondary");
        oneClickQrBtn.setLayoutParams(addLp);
        accCard.addView(oneClickQrBtn);

        Button logoutBtn = UiKit.button(this, "退出本机当前登录账号", "danger");
        logoutBtn.setLayoutParams(addLp);
        logoutBtn.setVisibility(View.GONE);
        accCard.addView(logoutBtn);

        // Check live local account status on open
        ioPool.execute(() -> {
            try {
                String st = client.getLocalAccountStatus("primary");
                if ("authorized".equals(st)) {
                    String who = client.getLocalAccountDisplayName("primary");
                    uiHandler.post(() -> {
                        loginHint.setText("● 当前本机已登录：" + who);
                        loginHint.setTextColor(UiKit.SUCCESS);
                        logoutBtn.setVisibility(View.VISIBLE);
                    });
                }
            } catch (Exception ignored) {}
        });

        final Runnable startQrWatcher = () -> ioPool.execute(() -> {
            for (int i = 0; i < 45 && "settings".equals(activeTab); i++) {
                try {
                    Thread.sleep(1500);
                    String st = client.getLocalAccountStatus("primary");
                    if ("authorized".equals(st)) {
                        client.syncLocalChats("primary");
                        String who = client.getLocalAccountDisplayName("primary");
                        uiHandler.post(() -> {
                            qrImg.setVisibility(View.GONE);
                            loginHint.setText("✓ 扫码登录成功（" + who + "），已自动同步会话！");
                            loginHint.setTextColor(UiKit.SUCCESS);
                            logoutBtn.setVisibility(View.VISIBLE);
                            toast("本机 Telegram 登录成功！");
                            bootstrapActiveNode();
                        });
                        break;
                    }
                    if ("password_required".equals(st) || "awaiting_password".equals(st)) {
                        uiHandler.post(() -> {
                            qrImg.setVisibility(View.GONE);
                            loginHint.setText("🔐 扫码成功！该账号开启了两步验证 (2FA)，请在上方填写两步验证密码并点击「提交验证码完成登录」。");
                            loginHint.setTextColor(UiKit.WARNING);
                            pwd2faBox.requestFocus();
                        });
                        break;
                    }
                } catch (Exception ignored) { break; }
            }
        });

        oneClickQrBtn.setOnClickListener(v -> {
            loginHint.setText("正在连接 Telegram 生成登录二维码…");
            loginHint.setTextColor(UiKit.ACCENT);
            ioPool.execute(() -> {
                try {
                    Bitmap bmp = client.startAndFetchLocalQr("primary");
                    uiHandler.post(() -> {
                        qrImg.setImageBitmap(bmp);
                        qrImg.setVisibility(View.VISIBLE);
                        loginHint.setText("请用另一台已登录 Telegram 的手机/平板：设置 → 设备 → 扫描上方二维码");
                        loginHint.setTextColor(UiKit.ACCENT);
                    });
                    startQrWatcher.run();
                } catch (Exception e) {
                    uiHandler.post(() -> {
                        loginHint.setText("生成二维码失败：" + e.getMessage() + "（请先检查上方代理是否启用并连通）");
                        loginHint.setTextColor(UiKit.DANGER);
                        toast("二维码生成失败: " + e.getMessage());
                    });
                }
            });
        });

        sendSmsBtn.setOnClickListener(v -> {
            String phone = phoneBox.getText().toString().trim();
            if (phone.isEmpty()) {
                toast("请输入带国际区号的手机号（如 +8613800000000）");
                return;
            }
            loginHint.setText("正在连接 Telegram 请求发送验证码…");
            loginHint.setTextColor(UiKit.ACCENT);
            ioPool.execute(() -> {
                try {
                    client.startLocalPhone("primary", phone);
                    uiHandler.post(() -> {
                        qrImg.setVisibility(View.GONE);
                        loginHint.setText("✓ 验证码已发送至您的 Telegram 客户端（或短信），请输入验证码后点击提交。");
                        loginHint.setTextColor(UiKit.SUCCESS);
                        toast("验证码已发送");
                        codeBox.requestFocus();
                    });
                } catch (Exception e) {
                    uiHandler.post(() -> {
                        loginHint.setText("发送验证码失败：" + e.getMessage());
                        loginHint.setTextColor(UiKit.DANGER);
                        toast(e.getMessage());
                    });
                }
            });
        });

        verifyBtn.setOnClickListener(v -> ioPool.execute(() -> {
            try {
                String code = codeBox.getText().toString().trim();
                String pwd = pwd2faBox.getText().toString();
                if (code.isEmpty() && pwd.isEmpty()) {
                    uiHandler.post(() -> toast("请输入收到的验证码（或两步验证密码）"));
                    return;
                }
                String st = "";
                if (!code.isEmpty()) {
                    st = client.submitLocalCode("primary", code);
                }
                if (("password_required".equals(st) || "awaiting_password".equals(st)) && pwd.isEmpty()) {
                    uiHandler.post(() -> {
                        codeBox.setText("");
                        loginHint.setText("🔐 验证码通过！该账号开启了两步验证 (2FA)，请输入两步验证密码后再点一次提交。");
                        loginHint.setTextColor(UiKit.WARNING);
                        toast("请输入两步验证密码");
                        pwd2faBox.requestFocus();
                    });
                    return;
                }
                if (!pwd.isEmpty()) {
                    client.submitLocalPassword("primary", pwd);
                }
                client.syncLocalChats("primary");
                String who = client.getLocalAccountDisplayName("primary");
                uiHandler.post(() -> {
                    codeBox.setText("");
                    pwd2faBox.setText("");
                    loginHint.setText("✓ 本机登录成功：" + who);
                    loginHint.setTextColor(UiKit.SUCCESS);
                    logoutBtn.setVisibility(View.VISIBLE);
                    toast("本机 Telegram 登录成功！");
                    bootstrapActiveNode();
                });
            } catch (Exception e) {
                uiHandler.post(() -> {
                    loginHint.setText("验证失败：" + e.getMessage());
                    loginHint.setTextColor(UiKit.DANGER);
                    toast("验证失败: " + e.getMessage());
                });
            }
        }));

        logoutBtn.setOnClickListener(v -> ioPool.execute(() -> {
            try {
                client.logoutLocalAccount("primary");
                uiHandler.post(() -> {
                    qrImg.setVisibility(View.GONE);
                    logoutBtn.setVisibility(View.GONE);
                    loginHint.setText("已退出登录。可随时重新使用手机号或二维码登录。");
                    loginHint.setTextColor(UiKit.TEXT_SEC);
                    toast("已退出本机账号");
                    bootstrapActiveNode();
                });
            } catch (Exception e) { uiHandler.post(() -> toast("退出失败: " + e.getMessage())); }
        }));

        // 3. Collapsible Optional Custom API Credentials
        Button advToggleBtn = UiKit.button(this, "▸ 高级选项：自定义 API ID / Hash（可选，默认免填）", "secondary");
        advToggleBtn.setLayoutParams(addLp);
        accCard.addView(advToggleBtn);

        LinearLayout advBox = new LinearLayout(this);
        advBox.setOrientation(LinearLayout.VERTICAL);
        advBox.setVisibility(View.GONE);

        EditText apiIdBox = UiKit.input(this, "自定义 API ID（可选，留空恢复内置默认凭据）", false);
        apiIdBox.setLayoutParams(addLp);
        advBox.addView(apiIdBox);

        EditText apiHashBox = UiKit.input(this, "自定义 API Hash（可选，留空恢复内置默认凭据）", true);
        apiHashBox.setLayoutParams(addLp);
        advBox.addView(apiHashBox);

        Button saveCustomBtn = UiKit.button(this, "保存自定义凭据设置", "secondary");
        saveCustomBtn.setLayoutParams(addLp);
        saveCustomBtn.setOnClickListener(v -> ioPool.execute(() -> {
            try {
                String rawId = apiIdBox.getText().toString().trim();
                String rawHash = apiHashBox.getText().toString().trim();
                int aid = 0;
                if (!rawId.isEmpty() || !rawHash.isEmpty()) {
                    if (rawId.isEmpty() || rawHash.isEmpty()) {
                        uiHandler.post(() -> toast("自定义 API 凭据需同时填写 API ID 与 API Hash；留空则恢复内置凭据"));
                        return;
                    }
                    aid = Integer.parseInt(rawId);
                }
                client.saveLocalAccount("primary", "手机账号", aid, rawHash);
                final boolean custom = aid > 0;
                uiHandler.post(() -> toast(custom ? "已保存自定义 API 凭据" : "已恢复使用内置默认 API 凭据"));
            } catch (Exception e) { uiHandler.post(() -> toast("保存失败: " + e.getMessage())); }
        }));
        advBox.addView(saveCustomBtn);
        accCard.addView(advBox);

        advToggleBtn.setOnClickListener(v -> {
            boolean open = advBox.getVisibility() != View.VISIBLE;
            advBox.setVisibility(open ? View.VISIBLE : View.GONE);
            advToggleBtn.setText((open ? "▾ " : "▸ ") + "高级选项：自定义 API ID / Hash（可选，默认免填）");
        });

        wrap.addView(accCard);
        scroll.addView(wrap);
        return scroll;
    }

    private void toast(String msg) {
        Toast.makeText(this, msg, Toast.LENGTH_SHORT).show();
    }
}
