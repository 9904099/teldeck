using System.Diagnostics;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using System.Windows.Threading;
using Microsoft.Win32;

namespace Teldeck.Desktop;

public sealed class MainWindow : Window
{
    private readonly DesktopSettings _settings;
    private readonly LocalEngineHost _localEngine;
    private readonly NodeProfile _localProfile;
    private TrayHelper? _tray;
    private bool _explicitExit;

    private TeldeckApiClient _client;
    private readonly DispatcherTimer _pollTimer;
    private bool _pollBusy;

    private string? _localAccountId;
    private string _activeTab = "queue"; // queue, completed, chats, media, remote, settings
    private string _currentLocalSaveDir = "";
    private string _currentRemoteSubDir = "";

    private List<DownloadTaskItem> _allTasks = new();
    private readonly HashSet<string> _selectedTaskIds = new();
    private string _taskSearchQuery = "";

    private List<ChatItem> _chats = new();
    private ChatItem? _selectedChat;
    private List<MessageItem> _currentChatMessages = new();
    private readonly Dictionary<string, MediaItem> _convCheckedMedia = new();
    private bool _convMediaOnly;
    private bool _convHideDownloaded;
    private string _convSearchQuery = "";

    private List<MediaItem> _mediaItems = new();
    private readonly Dictionary<string, MediaItem> _checkedMediaMap = new();
    private readonly HashSet<long> _mediaCheckedChatIds = new();
    private bool _mediaAllChats;
    private int _mediaOffset;
    private int _mediaTotal;

    // Persistent UI elements
    private readonly StackPanel _nodeSwitcherPanel = new() { Orientation = Orientation.Horizontal };
    private readonly Border _modeBanner = new() { Padding = new Thickness(14, 7, 14, 7), BorderThickness = new Thickness(0, 0, 0, 1) };
    private readonly TextBlock _modeBannerText = new() { FontSize = 12.5, FontWeight = FontWeights.SemiBold };
    private readonly TextBlock _topAccountBadge = new() { FontSize = 12.5, VerticalAlignment = VerticalAlignment.Center };

    private readonly Dictionary<string, Button> _navButtons = new();
    private readonly TextBlock _navQueueCount = Theme.MakeLabel("0", 12, Theme.AccentHover, bold: true);
    private readonly TextBlock _navDoneCount = Theme.MakeLabel("0", 12, Theme.TextSecondary, bold: true);
    private readonly ContentControl _workspaceHost = new();

    // Status bar elements
    private readonly TextBlock _sbNodeText = Theme.MakeLabel("💻 本机", 12, Theme.AccentHover, bold: true);
    private readonly TextBlock _sbDirText = Theme.MakeLabel("目录加载中…", 12, Theme.TextSecondary);
    private readonly TextBlock _sbSpeedText = Theme.MakeLabel("0 B/s", 12.5, Theme.Accent, bold: true);
    private readonly TextBlock _sbQueueText = Theme.MakeLabel("0 下载中 · 0 排队", 12, Theme.TextSecondary);
    private readonly TextBlock _sbTuningText = Theme.MakeLabel("2×4 并发", 12, Theme.TextSecondary);
    private readonly TextBlock _sbDiskText = Theme.MakeLabel("", 12, Theme.TextSecondary);

    // Subview dynamic containers
    private StackPanel? _taskRowsPanel;
    private TextBlock? _dirPillLabel;
    private StackPanel? _chatListPanel;
    private StackPanel? _messageListPanel;
    private TextBlock? _chatHeaderTitle;
    private Button? _convBatchDownloadBtn;
    private StackPanel? _mediaRowsPanel;
    private Button? _mediaChatPickerBtn;
    private TextBox? _mediaSearchBox;
    private ComboBox? _mediaTypeCombo;
    private ComboBox? _mediaStatusCombo;
    private CheckBox? _mediaHideDownloadedChk;
    private TextBlock? _mediaSummaryText;
    private Image? _qrImageControl;
    private TextBlock? _qrHintLabel;
    private CancellationTokenSource? _qrWatchCts;

    public MainWindow(DesktopSettings settings, LocalEngineHost localEngine)
    {
        _settings = settings;
        _localEngine = localEngine;
        _currentLocalSaveDir = settings.LocalDefaultDownloadDir;

        _localProfile = new NodeProfile
        {
            Id = "local",
            Name = $"本机 ({Environment.MachineName})",
            BaseUrl = _localEngine.BaseUrl,
            TrustSelfSigned = true
        };
        var initialNode = ResolveActiveProfile();
        _client = new TeldeckApiClient(initialNode);

        Title = "Teldeck · 高速 Telegram 媒体下载器";
        Width = 1280;
        Height = 820;
        MinWidth = 960;
        MinHeight = 620;
        WindowStartupLocation = WindowStartupLocation.CenterScreen;
        Background = Theme.BgWindow;
        FontFamily = Theme.UiFont;
        Theme.ApplyDarkTitleBar(this);

        Content = BuildShell();

        _tray = new TrayHelper(
            onOpen: () => Dispatcher.Invoke(() =>
            {
                Show();
                if (WindowState == WindowState.Minimized) WindowState = WindowState.Normal;
                Activate();
            }),
            onExit: () => Dispatcher.Invoke(() =>
            {
                _explicitExit = true;
                Close();
            }));

        _pollTimer = new DispatcherTimer { Interval = TimeSpan.FromSeconds(2.5) };
        _pollTimer.Tick += async (_, _) => await PollTickAsync();

        Loaded += async (_, _) =>
        {
            RenderNodeSwitcher();
            await BootstrapCurrentNodeAsync();
            _pollTimer.Start();
        };

        Closing += (_, e) =>
        {
            if (!_explicitExit && _settings.MinimizeToTray)
            {
                e.Cancel = true;
                Hide();
                _tray?.ShowBalloon("Teldeck 仍在后台运行", "下载任务继续执行中，双击托盘图标可恢复主窗口。");
                return;
            }
            _pollTimer.Stop();
            _qrWatchCts?.Cancel();
            _tray?.Dispose();
            _client.Dispose();
        };

        PreviewKeyDown += (_, e) =>
        {
            if ((Keyboard.Modifiers & ModifierKeys.Control) == ModifierKeys.Control && e.Key == Key.K)
            {
                SwitchTab("media");
                _mediaSearchBox?.Focus();
                e.Handled = true;
            }
        };
    }

    private NodeProfile ResolveActiveProfile()
    {
        _localProfile.BaseUrl = _localEngine.BaseUrl;
        if (_settings.ActiveNodeId == "local") return _localProfile;
        return _settings.RemoteNodes.FirstOrDefault(n => n.Id == _settings.ActiveNodeId) ?? _localProfile;
    }

    private UIElement BuildShell()
    {
        var root = new Grid();
        root.RowDefinitions.Add(new RowDefinition { Height = new GridLength(56) }); // Top bar
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });   // Node mode banner
        root.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) }); // Body
        root.RowDefinitions.Add(new RowDefinition { Height = new GridLength(34) }); // Status bar

        // 1. Top App Bar
        var topBar = new Border
        {
            Background = Theme.BgBar,
            BorderBrush = Theme.BorderSubtle,
            BorderThickness = new Thickness(0, 0, 0, 1),
            Padding = new Thickness(16, 0, 16, 0)
        };
        var topDock = new DockPanel { LastChildFill = false };

        var logoRow = new StackPanel { Orientation = Orientation.Horizontal, VerticalAlignment = VerticalAlignment.Center, Margin = new Thickness(0, 0, 20, 0) };
        logoRow.Children.Add(new Border
        {
            Background = Theme.Accent,
            CornerRadius = new CornerRadius(7),
            Width = 30,
            Height = 30,
            Margin = new Thickness(0, 0, 10, 0),
            Child = new TextBlock { Text = "⚡", FontSize = 16, Foreground = Brushes.White, HorizontalAlignment = HorizontalAlignment.Center, VerticalAlignment = VerticalAlignment.Center }
        });
        var titleStack = new StackPanel { VerticalAlignment = VerticalAlignment.Center };
        titleStack.Children.Add(Theme.MakeLabel("Teldeck", 15, Theme.TextPrimary, bold: true));
        titleStack.Children.Add(Theme.MakeLabel("Windows 原生工作站", 10.5, Theme.TextMuted));
        logoRow.Children.Add(titleStack);
        DockPanel.SetDock(logoRow, Dock.Left);
        topDock.Children.Add(logoRow);

        // Node Switcher (Local <-> fnOS / Remote Windows)
        var switcherScroll = new ScrollViewer
        {
            HorizontalScrollBarVisibility = ScrollBarVisibility.Auto,
            VerticalScrollBarVisibility = ScrollBarVisibility.Disabled,
            VerticalAlignment = VerticalAlignment.Center,
            Content = _nodeSwitcherPanel
        };
        DockPanel.SetDock(switcherScroll, Dock.Left);
        topDock.Children.Add(switcherScroll);

        // Right controls
        var rightRow = new StackPanel { Orientation = Orientation.Horizontal, VerticalAlignment = VerticalAlignment.Center };
        var refreshBtn = Theme.MakeButton("↻ 刷新", padding: new Thickness(10, 5, 10, 5));
        refreshBtn.Margin = new Thickness(10, 0, 0, 0);
        refreshBtn.Click += async (_, _) => await BootstrapCurrentNodeAsync();

        var pairBtn = Theme.MakeButton("+ 关联飞牛/远程", "primary", new Thickness(11, 5, 11, 5));
        pairBtn.Margin = new Thickness(10, 0, 0, 0);
        pairBtn.Click += async (_, _) => await OpenPairRemoteDialogAsync();

        _topAccountBadge.Foreground = Theme.TextSecondary;
        rightRow.Children.Add(_topAccountBadge);
        rightRow.Children.Add(refreshBtn);
        rightRow.Children.Add(pairBtn);
        DockPanel.SetDock(rightRow, Dock.Right);
        topDock.Children.Add(rightRow);

        topBar.Child = topDock;
        Grid.SetRow(topBar, 0);
        root.Children.Add(topBar);

        // 2. Mode Banner
        _modeBanner.BorderBrush = Theme.BorderSubtle;
        _modeBanner.Child = _modeBannerText;
        Grid.SetRow(_modeBanner, 1);
        root.Children.Add(_modeBanner);

        // 3. Body (Left Sidebar + Workspace)
        var bodyGrid = new Grid();
        bodyGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(210) });
        bodyGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });

        var sidebar = BuildSidebar();
        Grid.SetColumn(sidebar, 0);
        bodyGrid.Children.Add(sidebar);

        _workspaceHost.Margin = new Thickness(0);
        Grid.SetColumn(_workspaceHost, 1);
        bodyGrid.Children.Add(_workspaceHost);

        Grid.SetRow(bodyGrid, 2);
        root.Children.Add(bodyGrid);

        // 4. Bottom Transfer Status Bar
        var statusBar = new Border
        {
            Background = Theme.BgBar,
            BorderBrush = Theme.BorderSubtle,
            BorderThickness = new Thickness(0, 1, 0, 0),
            Padding = new Thickness(14, 0, 14, 0)
        };
        var sbDock = new DockPanel();
        var sbLeft = new StackPanel { Orientation = Orientation.Horizontal, VerticalAlignment = VerticalAlignment.Center };
        sbLeft.Children.Add(_sbNodeText);
        sbLeft.Children.Add(Theme.MakeLabel("  |  📁 ", 12, Theme.TextMuted));
        var dirBtn = new Button
        {
            Content = _sbDirText,
            Background = Brushes.Transparent,
            BorderThickness = new Thickness(0),
            Cursor = Cursors.Hand,
            ToolTip = "点击更改默认下载保存目录"
        };
        dirBtn.Click += async (_, _) => await ChooseDefaultDirectoryAsync();
        sbLeft.Children.Add(dirBtn);
        DockPanel.SetDock(sbLeft, Dock.Left);
        sbDock.Children.Add(sbLeft);

        var sbRight = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right, VerticalAlignment = VerticalAlignment.Center };
        sbRight.Children.Add(_sbSpeedText);
        sbRight.Children.Add(Theme.MakeLabel("   ·   ", 12, Theme.TextMuted));
        sbRight.Children.Add(_sbQueueText);
        sbRight.Children.Add(Theme.MakeLabel("   ·   ⚡ ", 12, Theme.TextMuted));
        sbRight.Children.Add(_sbTuningText);
        sbRight.Children.Add(Theme.MakeLabel("   ", 12, Theme.TextMuted));
        sbRight.Children.Add(_sbDiskText);
        DockPanel.SetDock(sbRight, Dock.Right);
        sbDock.Children.Add(sbRight);

        statusBar.Child = sbDock;
        Grid.SetRow(statusBar, 3);
        root.Children.Add(statusBar);

        return root;
    }

    private UIElement BuildSidebar()
    {
        var border = new Border
        {
            Background = Theme.BgSidebar,
            BorderBrush = Theme.BorderSubtle,
            BorderThickness = new Thickness(0, 0, 1, 0),
            Padding = new Thickness(10, 14, 10, 14)
        };
        var stack = new StackPanel();

        stack.Children.Add(MakeSectionHeader("传输中心"));
        stack.Children.Add(MakeNavButton("queue", "⬇  正在下载", _navQueueCount));
        stack.Children.Add(MakeNavButton("completed", "✓  已完成", _navDoneCount));

        stack.Children.Add(MakeSectionHeader("Telegram 资源"));
        stack.Children.Add(MakeNavButton("chats", "💬  对话浏览"));
        stack.Children.Add(MakeNavButton("media", "🖼  媒体检索"));

        stack.Children.Add(MakeSectionHeader("多端互联与系统"));
        stack.Children.Add(MakeNavButton("remote", "🔗  远程互联"));
        stack.Children.Add(MakeNavButton("settings", "⚙  系统设置"));

        border.Child = stack;
        return border;
    }

    private static TextBlock MakeSectionHeader(string title) => new()
    {
        Text = title,
        Foreground = Theme.TextMuted,
        FontSize = 11.5,
        FontWeight = FontWeights.SemiBold,
        Margin = new Thickness(10, 12, 0, 6)
    };

    private Button MakeNavButton(string tabKey, string label, TextBlock? rightCounter = null)
    {
        var dock = new DockPanel { Width = 166 };
        if (rightCounter != null)
        {
            DockPanel.SetDock(rightCounter, Dock.Right);
            dock.Children.Add(rightCounter);
        }
        dock.Children.Add(new TextBlock { Text = label, FontSize = 13.5, VerticalAlignment = VerticalAlignment.Center });

        var btn = Theme.MakeButton("", tabKey == _activeTab ? "active-pill" : "ghost", new Thickness(11, 8, 11, 8));
        btn.Content = dock;
        btn.HorizontalContentAlignment = HorizontalAlignment.Stretch;
        btn.Margin = new Thickness(0, 0, 0, 4);
        btn.Click += (_, _) => SwitchTab(tabKey);
        _navButtons[tabKey] = btn;
        return btn;
    }

    private void RenderNodeSwitcher()
    {
        _nodeSwitcherPanel.Children.Clear();
        var allNodes = new List<NodeProfile> { _localProfile };
        allNodes.AddRange(_settings.RemoteNodes);

        foreach (var node in allNodes)
        {
            bool active = node.Id == _client.Profile.Id;
            var btn = Theme.MakeButton(
                node.IsLocal ? "💻 本机" : $"🖥️ {node.Name}",
                active ? "active-pill" : "secondary",
                new Thickness(11, 5, 11, 5));
            btn.Margin = new Thickness(0, 0, 6, 0);
            btn.ToolTip = node.IsLocal ? $"操作本机 Windows 下载引擎 ({node.BaseUrl})" : $"直接远程操作 {node.Name} ({node.BaseUrl})";
            var captured = node;
            btn.Click += async (_, _) => await SwitchActiveNodeAsync(captured);
            _nodeSwitcherPanel.Children.Add(btn);
        }

        if (_client.Profile.IsLocal)
        {
            _modeBanner.Background = Theme.BrushOf("#102338");
            _modeBannerText.Foreground = Theme.AccentHover;
            _modeBannerText.Text = $"💻 当前正在操作：Windows 本机模式  —  支持自由选择任意盘符与文件夹（C:\\ / D:\\ / E:\\ 等），本地下载引擎独立运行中。";
        }
        else
        {
            _modeBanner.Background = Theme.SuccessSoft;
            _modeBannerText.Foreground = Theme.Success;
            _modeBannerText.Text = $"🌐 当前正在远程操作：[{_client.Profile.Name}] ({_client.Profile.BaseUrl})  —  您的浏览、新建下载与暂停/删除均直接作用于该远程主机；随时可点击上方「💻 本机」切回本地。";
        }
    }

    private async Task SwitchActiveNodeAsync(NodeProfile target)
    {
        if (target.Id == _client.Profile.Id) return;
        _settings.ActiveNodeId = target.Id;
        _settings.Save();

        _client.Dispose();
        _localProfile.BaseUrl = _localEngine.BaseUrl;
        _client = new TeldeckApiClient(target.IsLocal ? _localProfile : target);

        _selectedTaskIds.Clear();
        _checkedMediaMap.Clear();
        _convCheckedMedia.Clear();
        _mediaCheckedChatIds.Clear();
        _mediaAllChats = false;
        _chats.Clear();
        _selectedChat = null;
        _mediaItems.Clear();

        RenderNodeSwitcher();
        await BootstrapCurrentNodeAsync();
    }

    private async Task BootstrapCurrentNodeAsync()
    {
        try
        {
            if (_client.Profile.IsLocal)
            {
                var accounts = await _client.GetLocalAccountsAsync();
                if (accounts.Count > 0 && (string.IsNullOrEmpty(_localAccountId) || !accounts.Any(a => a.Id == _localAccountId)))
                {
                    _localAccountId = accounts[0].Id;
                }
            }
            await RefreshSnapshotAndDownloadsAsync();
            if (_chats.Count == 0)
            {
                try { _chats = await _client.GetChatsAsync(_localAccountId); } catch { }
            }
        }
        catch (Exception ex)
        {
            _topAccountBadge.Text = $"连接异常：{ex.Message}";
        }
        RebuildActiveView();
    }

    private async Task PollTickAsync()
    {
        if (_pollBusy || !IsVisible) return;
        _pollBusy = true;
        try
        {
            await RefreshSnapshotAndDownloadsAsync();
            if (_activeTab == "queue" || _activeTab == "completed")
            {
                RenderTaskRows();
            }
        }
        catch { }
        finally
        {
            _pollBusy = false;
        }
    }

    private async Task RefreshSnapshotAndDownloadsAsync()
    {
        var snap = await _client.GetWorkspaceSnapshotAsync(_localAccountId);
        _allTasks = await _client.GetDownloadsAsync();

        int activeCount = _allTasks.Count(t => t.Status != "completed");
        int doneCount = _allTasks.Count(t => t.Status == "completed");
        _navQueueCount.Text = activeCount.ToString();
        _navDoneCount.Text = doneCount.ToString();

        if (_client.Profile.IsLocal)
        {
            if (!string.IsNullOrWhiteSpace(snap.SelectedDirectory))
                _currentLocalSaveDir = snap.SelectedDirectory;
            _sbNodeText.Text = "💻 本机";
            _sbNodeText.Foreground = Theme.AccentHover;
            _sbDirText.Text = _currentLocalSaveDir;
        }
        else
        {
            _currentRemoteSubDir = snap.SelectedDirectory ?? "";
            _sbNodeText.Text = $"🌐 {snap.NodeName}";
            _sbNodeText.Foreground = Theme.Success;
            _sbDirText.Text = string.IsNullOrEmpty(_currentRemoteSubDir) ? $"[{snap.NodeName}] 默认下载根" : $"[{snap.NodeName}] / {_currentRemoteSubDir}";
        }
        if (_dirPillLabel != null) _dirPillLabel.Text = $"📁 当前默认保存位置：{_sbDirText.Text}";

        var acc = snap.Account;
        if (acc != null && acc.Status == "authorized")
        {
            var who = !string.IsNullOrEmpty(acc.DisplayName) ? acc.DisplayName : acc.AccountId;
            _topAccountBadge.Text = $"● 已连接 · {who} (v{snap.Version})";
            _topAccountBadge.Foreground = Theme.Success;
        }
        else
        {
            _topAccountBadge.Text = _client.Profile.IsLocal ? "○ 本机未登录 Telegram（可在系统设置扫码）" : $"● 已连接远程 {snap.NodeName}";
            _topAccountBadge.Foreground = Theme.TextSecondary;
        }

        double speed = snap.Overview?.TotalSpeedBps ?? _allTasks.Sum(t => t.SpeedBps);
        int running = _allTasks.Count(t => t.Status == "running");
        int queued = _allTasks.Count(t => t.Status == "queued" || t.Status == "retry_wait");
        _sbSpeedText.Text = Formatters.Speed(speed);
        _sbQueueText.Text = $"{running} 下载中 · {queued} 排队";
        if (snap.DownloadSettings != null)
        {
            var lim = snap.DownloadSettings.GlobalSpeedLimit > 0 ? $" · 限速 {Formatters.Speed(snap.DownloadSettings.GlobalSpeedLimit)}" : " · 全速";
            _sbTuningText.Text = $"{snap.DownloadSettings.MaxConcurrent}×{snap.DownloadSettings.Parallel}{lim}";
        }
        if (snap.Overview is { DiskFreeBytes: > 0 })
        {
            _sbDiskText.Text = $"|  磁盘剩余 {Formatters.Bytes(snap.Overview.DiskFreeBytes)}";
        }
        else
        {
            _sbDiskText.Text = "";
        }
    }

    private void SwitchTab(string tabKey)
    {
        _activeTab = tabKey;
        foreach (var kv in _navButtons)
        {
            bool active = kv.Key == tabKey;
            kv.Value.Background = active ? Theme.AccentSoft : Brushes.Transparent;
            kv.Value.Foreground = active ? Theme.AccentHover : Theme.TextPrimary;
            kv.Value.BorderBrush = active ? Theme.Accent : Brushes.Transparent;
        }
        RebuildActiveView();
    }

    private void RebuildActiveView()
    {
        _workspaceHost.Content = _activeTab switch
        {
            "queue" => BuildDownloadsView(completedMode: false),
            "completed" => BuildDownloadsView(completedMode: true),
            "chats" => BuildChatsView(),
            "media" => BuildMediaSearchView(),
            "remote" => BuildRemoteInterconnectView(),
            "settings" => BuildSettingsView(),
            _ => BuildDownloadsView(false)
        };
    }

    // ═══════════════════ VIEW 1 & 2: TRANSMISSION CENTER ═══════════════════
    private UIElement BuildDownloadsView(bool completedMode)
    {
        var grid = new Grid { Margin = new Thickness(18) };
        grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        grid.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });

        // Directory bar
        var dirBar = Theme.MakeCard(new DockPanel(), new Thickness(12, 9, 12, 9), new Thickness(0, 0, 0, 10));
        var dirDock = (DockPanel)dirBar.Child;
        var changeDirBtn = Theme.MakeButton(_client.Profile.IsLocal ? "📁 自由选择任意文件夹…" : "📁 切换/新建远程子目录…", "primary", new Thickness(11, 5, 11, 5));
        changeDirBtn.Click += async (_, _) => await ChooseDefaultDirectoryAsync();
        DockPanel.SetDock(changeDirBtn, Dock.Right);
        dirDock.Children.Add(changeDirBtn);

        if (_client.Profile.IsLocal)
        {
            var openDirBtn = Theme.MakeButton("📂 打开保存目录", padding: new Thickness(10, 5, 10, 5));
            openDirBtn.Margin = new Thickness(8, 0, 8, 0);
            openDirBtn.Click += (_, _) => OpenFolderInExplorer(_currentLocalSaveDir);
            DockPanel.SetDock(openDirBtn, Dock.Right);
            dirDock.Children.Add(openDirBtn);
        }

        _dirPillLabel = Theme.MakeLabel($"📁 当前默认保存位置：{_sbDirText.Text}", 13, Theme.TextPrimary, bold: true);
        dirDock.Children.Add(_dirPillLabel);
        Grid.SetRow(dirBar, 0);
        grid.Children.Add(dirBar);

        // Action toolbar
        var opsDock = new DockPanel { Margin = new Thickness(0, 0, 0, 12) };
        var leftOps = new StackPanel { Orientation = Orientation.Horizontal };

        if (!completedMode)
        {
            var startAllBtn = Theme.MakeButton("▶ 全部开始", "primary");
            startAllBtn.Margin = new Thickness(0, 0, 8, 0);
            startAllBtn.Click += async (_, _) =>
            {
                var ids = VisibleTasks(false).Where(t => t.Status != "running").Select(t => t.Id).ToList();
                await ExecuteBatchTaskActionAsync(ids, "start");
            };
            var pauseAllBtn = Theme.MakeButton("⏸ 全部暂停");
            pauseAllBtn.Margin = new Thickness(0, 0, 8, 0);
            pauseAllBtn.Click += async (_, _) =>
            {
                var ids = VisibleTasks(false).Where(t => t.Status == "running" || t.Status == "queued" || t.Status == "retry_wait" || t.Status == "network_wait").Select(t => t.Id).ToList();
                await ExecuteBatchTaskActionAsync(ids, "pause");
            };
            var prioBtn = Theme.MakeButton("⬆ 优先所选");
            prioBtn.Margin = new Thickness(0, 0, 8, 0);
            prioBtn.Click += async (_, _) => await ExecuteBatchTaskActionAsync(_selectedTaskIds, "prioritize");

            leftOps.Children.Add(startAllBtn);
            leftOps.Children.Add(pauseAllBtn);
            leftOps.Children.Add(prioBtn);
        }

        var selAllBtn = Theme.MakeButton("全选");
        selAllBtn.Margin = new Thickness(0, 0, 8, 0);
        selAllBtn.Click += (_, _) =>
        {
            foreach (var t in VisibleTasks(completedMode)) _selectedTaskIds.Add(t.Id);
            RenderTaskRows();
        };
        var clearSelBtn = Theme.MakeButton("取消选择");
        clearSelBtn.Margin = new Thickness(0, 0, 8, 0);
        clearSelBtn.Click += (_, _) => { _selectedTaskIds.Clear(); RenderTaskRows(); };

        var delSelBtn = Theme.MakeButton("🗑 删除所选", "danger");
        delSelBtn.Click += async (_, _) => await PromptAndDeleteTasksAsync(_selectedTaskIds.ToList());

        leftOps.Children.Add(selAllBtn);
        leftOps.Children.Add(clearSelBtn);
        leftOps.Children.Add(delSelBtn);
        DockPanel.SetDock(leftOps, Dock.Left);
        opsDock.Children.Add(leftOps);

        var searchBox = Theme.MakeTextBox("筛选任务文件名…", 220);
        searchBox.Text = _taskSearchQuery;
        searchBox.HorizontalAlignment = HorizontalAlignment.Right;
        searchBox.TextChanged += (_, _) =>
        {
            _taskSearchQuery = searchBox.Text.Trim();
            RenderTaskRows();
        };
        DockPanel.SetDock(searchBox, Dock.Right);
        opsDock.Children.Add(searchBox);

        Grid.SetRow(opsDock, 1);
        grid.Children.Add(opsDock);

        // Task list scroll
        _taskRowsPanel = new StackPanel();
        var scroll = new ScrollViewer
        {
            VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            Content = _taskRowsPanel
        };
        Grid.SetRow(scroll, 2);
        grid.Children.Add(scroll);

        RenderTaskRows();
        return grid;
    }

    private List<DownloadTaskItem> VisibleTasks(bool completedMode)
    {
        var q = _taskSearchQuery.ToLowerInvariant();
        return _allTasks
            .Where(t => completedMode ? t.Status == "completed" : t.Status != "completed")
            .Where(t => string.IsNullOrEmpty(q) || t.FileName.ToLowerInvariant().Contains(q) || t.TargetPath.ToLowerInvariant().Contains(q))
            .ToList();
    }

    private void RenderTaskRows()
    {
        if (_taskRowsPanel == null) return;
        bool completedMode = _activeTab == "completed";
        var tasks = VisibleTasks(completedMode);
        _taskRowsPanel.Children.Clear();

        if (tasks.Count == 0)
        {
            _taskRowsPanel.Children.Add(Theme.MakeCard(
                Theme.MakeLabel(completedMode ? "暂无已完成下载任务。" : "当前队列为空。前往「对话浏览」或「媒体检索」选择文件新建高速下载。", 13.5, Theme.TextSecondary),
                new Thickness(24)));
            return;
        }

        foreach (var task in tasks)
        {
            var rowGrid = new Grid();
            rowGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(30) });
            rowGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
            rowGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });

            var cb = new CheckBox
            {
                IsChecked = _selectedTaskIds.Contains(task.Id),
                VerticalAlignment = VerticalAlignment.Center
            };
            var captured = task;
            cb.Click += (_, _) =>
            {
                if (cb.IsChecked == true) _selectedTaskIds.Add(captured.Id);
                else _selectedTaskIds.Remove(captured.Id);
            };
            Grid.SetColumn(cb, 0);
            rowGrid.Children.Add(cb);

            // Middle details + progress bar
            var mid = new StackPanel { Margin = new Thickness(4, 0, 14, 0) };
            var titleRow = new DockPanel();
            var statusBrush = captured.Status switch
            {
                "running" => Theme.Accent,
                "completed" => Theme.Success,
                "failed" or "blocked_source_changed" => Theme.Danger,
                "paused" => Theme.Warning,
                _ => Theme.TextSecondary
            };
            var statusBadge = Theme.MakePill(Formatters.StatusText(captured.Status), Theme.BgElevated, statusBrush);
            statusBadge.Margin = new Thickness(0, 0, 8, 0);
            DockPanel.SetDock(statusBadge, Dock.Left);
            titleRow.Children.Add(statusBadge);
            titleRow.Children.Add(new TextBlock
            {
                Text = captured.FileName,
                Foreground = Theme.TextPrimary,
                FontSize = 13.5,
                FontWeight = FontWeights.SemiBold,
                TextTrimming = TextTrimming.CharacterEllipsis,
                VerticalAlignment = VerticalAlignment.Center
            });
            mid.Children.Add(titleRow);

            var progBar = new ProgressBar
            {
                Minimum = 0,
                Maximum = 1,
                Value = captured.ProgressRatio,
                Height = 6,
                Background = Theme.BgInput,
                Foreground = captured.Status == "completed" ? Theme.Success : Theme.Accent,
                BorderThickness = new Thickness(0),
                Margin = new Thickness(0, 7, 0, 5)
            };
            mid.Children.Add(progBar);

            var metaParts = new List<string>
            {
                $"{Formatters.Bytes(captured.DownloadedBytes)} / {Formatters.Bytes(captured.ExpectedSize)} ({captured.ProgressRatio * 100:0.0}%)"
            };
            if (captured.Status == "running" && captured.SpeedBps > 0)
            {
                metaParts.Add($"⚡ {Formatters.Speed(captured.SpeedBps)}");
                var eta = Formatters.Eta(captured.EtaSeconds);
                if (!string.IsNullOrEmpty(eta)) metaParts.Add(eta);
            }
            if (!string.IsNullOrEmpty(captured.TargetPath))
                metaParts.Add($"📁 {Path.GetDirectoryName(captured.TargetPath)}");
            if (!string.IsNullOrEmpty(captured.LastError))
                metaParts.Add($"⚠ {captured.LastError}");

            mid.Children.Add(new TextBlock
            {
                Text = string.Join("   ·   ", metaParts),
                Foreground = !string.IsNullOrEmpty(captured.LastError) ? Theme.Warning : Theme.TextSecondary,
                FontSize = 12,
                TextTrimming = TextTrimming.CharacterEllipsis
            });
            Grid.SetColumn(mid, 1);
            rowGrid.Children.Add(mid);

            // Right quick action buttons
            var acts = new StackPanel { Orientation = Orientation.Horizontal, VerticalAlignment = VerticalAlignment.Center };
            if (captured.Status == "completed")
            {
                if (_client.Profile.IsLocal && !string.IsNullOrEmpty(captured.TargetPath))
                {
                    var openBtn = Theme.MakeButton("打开", padding: new Thickness(9, 4, 9, 4));
                    openBtn.Margin = new Thickness(0, 0, 6, 0);
                    openBtn.Click += (_, _) => OpenFileWithShell(captured.TargetPath);

                    var revealBtn = Theme.MakeButton("📂 定位文件", padding: new Thickness(9, 4, 9, 4));
                    revealBtn.Margin = new Thickness(0, 0, 6, 0);
                    revealBtn.Click += (_, _) => RevealFileInExplorer(captured.TargetPath);

                    acts.Children.Add(openBtn);
                    acts.Children.Add(revealBtn);
                }
            }
            else if (captured.Status == "running" || captured.Status == "queued" || captured.Status == "retry_wait" || captured.Status == "network_wait")
            {
                var pauseBtn = Theme.MakeButton("⏸ 暂停", padding: new Thickness(9, 4, 9, 4));
                pauseBtn.Margin = new Thickness(0, 0, 6, 0);
                pauseBtn.Click += async (_, _) => await ExecuteSingleTaskActionAsync(captured.Id, "pause");
                acts.Children.Add(pauseBtn);
            }
            else
            {
                var resumeBtn = Theme.MakeButton("▶ 继续", "primary", new Thickness(9, 4, 9, 4));
                resumeBtn.Margin = new Thickness(0, 0, 6, 0);
                resumeBtn.Click += async (_, _) => await ExecuteSingleTaskActionAsync(captured.Id, captured.Status == "failed" ? "retry" : "resume");
                acts.Children.Add(resumeBtn);
            }

            var delBtn = Theme.MakeButton("删除", "danger", new Thickness(9, 4, 9, 4));
            delBtn.Click += async (_, _) => await PromptAndDeleteTasksAsync(new List<string> { captured.Id });
            acts.Children.Add(delBtn);

            Grid.SetColumn(acts, 2);
            rowGrid.Children.Add(acts);

            var card = Theme.MakeCard(rowGrid, new Thickness(12, 10, 12, 10), new Thickness(0, 0, 0, 8));
            card.ContextMenu = BuildTaskContextMenu(captured);
            _taskRowsPanel.Children.Add(card);
        }
    }

    private ContextMenu BuildTaskContextMenu(DownloadTaskItem task)
    {
        var menu = new ContextMenu();
        if (task.Status != "completed")
        {
            var startItem = new MenuItem { Header = "▶ 开始 / 继续下载" };
            startItem.Click += async (_, _) => await ExecuteSingleTaskActionAsync(task.Id, task.Status == "failed" ? "retry" : "resume");
            var pauseItem = new MenuItem { Header = "⏸ 暂停下载" };
            pauseItem.Click += async (_, _) => await ExecuteSingleTaskActionAsync(task.Id, "pause");
            var prioItem = new MenuItem { Header = "⬆ 优先插队置顶" };
            prioItem.Click += async (_, _) => await ExecuteBatchTaskActionAsync(new[] { task.Id }, "prioritize");
            menu.Items.Add(startItem);
            menu.Items.Add(pauseItem);
            menu.Items.Add(prioItem);
            menu.Items.Add(new Separator());
        }
        else if (_client.Profile.IsLocal && !string.IsNullOrEmpty(task.TargetPath))
        {
            var openItem = new MenuItem { Header = "▶ 使用系统默认程序打开文件" };
            openItem.Click += (_, _) => OpenFileWithShell(task.TargetPath);
            var revealItem = new MenuItem { Header = "📂 在 Windows 资源管理器中定位文件" };
            revealItem.Click += (_, _) => RevealFileInExplorer(task.TargetPath);
            menu.Items.Add(openItem);
            menu.Items.Add(revealItem);
            menu.Items.Add(new Separator());
        }

        var removeRecord = new MenuItem { Header = "🗑 仅移除任务记录（保留磁盘文件）" };
        removeRecord.Click += async (_, _) => await DeleteTasksDirectAsync(new List<string> { task.Id }, deleteFiles: false);
        var removeBoth = new MenuItem { Header = "🗑 彻底删除任务并删除磁盘文件…" };
        removeBoth.Click += async (_, _) => await PromptAndDeleteTasksAsync(new List<string> { task.Id });
        menu.Items.Add(removeRecord);
        menu.Items.Add(removeBoth);
        return menu;
    }

    // ═══════════════════ VIEW 3: CONVERSATIONS ═══════════════════
    private UIElement BuildChatsView()
    {
        var grid = new Grid { Margin = new Thickness(16) };
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(300) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(14) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });

        // Left Chat List
        var leftGrid = new Grid();
        leftGrid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        leftGrid.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });

        var searchDock = new DockPanel { Margin = new Thickness(0, 0, 0, 10) };
        var syncBtn = Theme.MakeButton("🔄 同步", padding: new Thickness(10, 6, 10, 6));
        syncBtn.Margin = new Thickness(8, 0, 0, 0);
        DockPanel.SetDock(syncBtn, Dock.Right);
        var chatFilterBox = Theme.MakeTextBox("搜索频道、群组、私聊…");
        syncBtn.Click += async (_, _) =>
        {
            syncBtn.IsEnabled = false;
            try
            {
                await _client.SyncChatsAsync(_localAccountId);
                _chats = await _client.GetChatsAsync(_localAccountId, chatFilterBox.Text.Trim());
                RenderChatList();
            }
            catch (Exception ex) { MessageBox.Show(this, ex.Message, "同步会话失败", MessageBoxButton.OK, MessageBoxImage.Warning); }
            finally { syncBtn.IsEnabled = true; }
        };
        chatFilterBox.TextChanged += async (_, _) =>
        {
            try
            {
                _chats = await _client.GetChatsAsync(_localAccountId, chatFilterBox.Text.Trim());
                RenderChatList();
            }
            catch { }
        };
        searchDock.Children.Add(syncBtn);
        searchDock.Children.Add(chatFilterBox);
        Grid.SetRow(searchDock, 0);
        leftGrid.Children.Add(searchDock);

        _chatListPanel = new StackPanel();
        var leftScroll = new ScrollViewer { VerticalScrollBarVisibility = ScrollBarVisibility.Auto, Content = _chatListPanel };
        Grid.SetRow(leftScroll, 1);
        leftGrid.Children.Add(leftScroll);
        Grid.SetColumn(Theme.MakeCard(leftGrid, new Thickness(12), new Thickness(0)), 0);
        grid.Children.Add(leftGrid.Parent as UIElement ?? leftGrid);

        // Right Messages Timeline (with Filter + Multi-Check Batch Download Bar)
        var rightGrid = new Grid();
        rightGrid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        rightGrid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        rightGrid.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });

        var headDock = new DockPanel { Margin = new Thickness(0, 0, 0, 8) };
        var jumpMediaBtn = Theme.MakeButton("🖼 在媒体检索中跨群筛选 →");
        jumpMediaBtn.Click += (_, _) => SwitchTab("media");
        DockPanel.SetDock(jumpMediaBtn, Dock.Right);
        _chatHeaderTitle = Theme.MakeLabel(_selectedChat != null ? $"{_selectedChat.DisplayTitle}" : "请从左侧选择一个会话", 15, Theme.TextPrimary, bold: true);
        headDock.Children.Add(jumpMediaBtn);
        headDock.Children.Add(_chatHeaderTitle);
        Grid.SetRow(headDock, 0);
        rightGrid.Children.Add(headDock);

        // Conversation Filter & Multi-Check Action Subbar
        var convSubDock = new DockPanel { Margin = new Thickness(0, 0, 0, 10) };
        var convRightBtns = new StackPanel { Orientation = Orientation.Horizontal };
        var convCheckPageBtn = Theme.MakeButton("勾选本页未下载", padding: new Thickness(10, 5, 10, 5));
        convCheckPageBtn.Margin = new Thickness(0, 0, 6, 0);
        convCheckPageBtn.Click += (_, _) =>
        {
            if (_selectedChat == null) return;
            foreach (var msg in _currentChatMessages)
            {
                if (msg.Media == null || msg.Media.Downloaded) continue;
                if (msg.Media.MessageId <= 0) msg.Media.MessageId = msg.Id;
                if (msg.Media.ChatId == 0) msg.Media.ChatId = _selectedChat.Id;
                _convCheckedMedia[msg.Media.UniqueKey] = msg.Media;
            }
            RenderConversationMessageCards(_selectedChat);
        };
        var convClearBtn = Theme.MakeButton("清空勾选", padding: new Thickness(10, 5, 10, 5));
        convClearBtn.Margin = new Thickness(0, 0, 6, 0);
        convClearBtn.Click += (_, _) =>
        {
            _convCheckedMedia.Clear();
            if (_selectedChat != null) RenderConversationMessageCards(_selectedChat);
        };
        _convBatchDownloadBtn = Theme.MakeButton($"⬇ 批量下载已选 ({_convCheckedMedia.Count})…", "primary", new Thickness(12, 5, 12, 5));
        _convBatchDownloadBtn.Click += async (_, _) =>
        {
            if (_selectedChat == null) return;
            if (_convCheckedMedia.Count == 0)
            {
                MessageBox.Show(this, "请先在下方消息列表中勾选要下载的媒体文件。", "提示", MessageBoxButton.OK, MessageBoxImage.Information);
                return;
            }
            await OpenNewDownloadModalAsync(_selectedChat.Id, _convCheckedMedia.Values.ToList());
        };
        convRightBtns.Children.Add(convCheckPageBtn);
        convRightBtns.Children.Add(convClearBtn);
        convRightBtns.Children.Add(_convBatchDownloadBtn);
        DockPanel.SetDock(convRightBtns, Dock.Right);

        var convFilters = new WrapPanel { VerticalAlignment = VerticalAlignment.Center };
        var onlyMediaChk = new CheckBox
        {
            Content = "只看含媒体",
            Foreground = Theme.TextPrimary,
            IsChecked = _convMediaOnly,
            VerticalAlignment = VerticalAlignment.Center,
            Margin = new Thickness(0, 0, 12, 0)
        };
        var hideDlChk = new CheckBox
        {
            Content = "过滤已下载",
            Foreground = Theme.TextPrimary,
            IsChecked = _convHideDownloaded,
            VerticalAlignment = VerticalAlignment.Center,
            Margin = new Thickness(0, 0, 12, 0)
        };
        var convSearchBox = Theme.MakeTextBox("筛选消息或文件名…", 170);
        convSearchBox.Text = _convSearchQuery;
        convSearchBox.Margin = new Thickness(0, 0, 8, 0);

        onlyMediaChk.Click += async (_, _) =>
        {
            _convMediaOnly = onlyMediaChk.IsChecked == true;
            if (_selectedChat != null) await LoadSelectedChatMessagesAsync(_selectedChat);
        };
        hideDlChk.Click += async (_, _) =>
        {
            _convHideDownloaded = hideDlChk.IsChecked == true;
            if (_selectedChat != null) await LoadSelectedChatMessagesAsync(_selectedChat);
        };
        convSearchBox.KeyDown += async (_, e) =>
        {
            if (e.Key == Key.Enter && _selectedChat != null)
            {
                _convSearchQuery = convSearchBox.Text.Trim();
                await LoadSelectedChatMessagesAsync(_selectedChat);
            }
        };
        var convFilterGoBtn = Theme.MakeButton("筛选", padding: new Thickness(10, 5, 10, 5));
        convFilterGoBtn.Click += async (_, _) =>
        {
            _convSearchQuery = convSearchBox.Text.Trim();
            if (_selectedChat != null) await LoadSelectedChatMessagesAsync(_selectedChat);
        };

        convFilters.Children.Add(onlyMediaChk);
        convFilters.Children.Add(hideDlChk);
        convFilters.Children.Add(convSearchBox);
        convFilters.Children.Add(convFilterGoBtn);
        convSubDock.Children.Add(convFilters);
        Grid.SetRow(convSubDock, 1);
        rightGrid.Children.Add(convSubDock);

        _messageListPanel = new StackPanel();
        var msgScroll = new ScrollViewer { VerticalScrollBarVisibility = ScrollBarVisibility.Auto, Content = _messageListPanel };
        Grid.SetRow(msgScroll, 2);
        rightGrid.Children.Add(msgScroll);

        var rightCard = Theme.MakeCard(rightGrid, new Thickness(14), new Thickness(0));
        Grid.SetColumn(rightCard, 2);
        grid.Children.Add(rightCard);

        RenderChatList();
        if (_selectedChat != null) _ = LoadSelectedChatMessagesAsync(_selectedChat);
        return grid;
    }

    private void RenderChatList()
    {
        if (_chatListPanel == null) return;
        _chatListPanel.Children.Clear();
        if (_chats.Count == 0)
        {
            _chatListPanel.Children.Add(Theme.MakeLabel("暂无已缓存会话，点击右上「同步」拉取列表。", 12.5, Theme.TextSecondary));
            return;
        }
        foreach (var chat in _chats)
        {
            bool active = _selectedChat?.Id == chat.Id;
            var btn = Theme.MakeButton($"[{chat.KindLabel}] {chat.DisplayTitle}", active ? "active-pill" : "ghost", new Thickness(10, 8, 10, 8));
            btn.HorizontalContentAlignment = HorizontalAlignment.Left;
            btn.Margin = new Thickness(0, 0, 0, 4);
            var captured = chat;
            btn.Click += async (_, _) =>
            {
                _selectedChat = captured;
                _convCheckedMedia.Clear();
                RenderChatList();
                await LoadSelectedChatMessagesAsync(captured);
            };
            _chatListPanel.Children.Add(btn);
        }
    }

    private async Task LoadSelectedChatMessagesAsync(ChatItem chat)
    {
        if (_messageListPanel == null) return;
        if (_chatHeaderTitle != null) _chatHeaderTitle.Text = $"{chat.DisplayTitle}（正在后台增量同步消息与媒体…）";
        _ = _client.TriggerChatMediaSyncAsync(_localAccountId, chat.Id);
        try
        {
            var page = await _client.GetMessagesAsync(
                _localAccountId,
                chat.Id,
                100,
                mediaOnly: _convMediaOnly,
                hideDownloaded: _convHideDownloaded,
                query: _convSearchQuery);
            _currentChatMessages = page.Items;
            if (_chatHeaderTitle != null)
            {
                var filterNote = (_convMediaOnly || _convHideDownloaded || !string.IsNullOrWhiteSpace(_convSearchQuery)) ? "（当前筛选命中）" : "";
                _chatHeaderTitle.Text = $"{chat.DisplayTitle}  ·  共 {page.Total} 条消息{filterNote}";
            }
            RenderConversationMessageCards(chat);
        }
        catch (Exception ex)
        {
            _messageListPanel.Children.Clear();
            _messageListPanel.Children.Add(Theme.MakeLabel($"读取消息失败：{ex.Message}", 13, Theme.Danger));
        }
    }

    private void RenderConversationMessageCards(ChatItem chat)
    {
        if (_messageListPanel == null) return;
        _messageListPanel.Children.Clear();
        if (_convBatchDownloadBtn != null)
            _convBatchDownloadBtn.Content = $"⬇ 批量下载已选 ({_convCheckedMedia.Count})…";

        if (_currentChatMessages.Count == 0)
        {
            _messageListPanel.Children.Add(Theme.MakeLabel("当前筛选条件下暂无匹配消息。", 13, Theme.TextSecondary));
            return;
        }

        foreach (var msg in _currentChatMessages)
        {
            var stack = new StackPanel();
            var sender = string.IsNullOrWhiteSpace(msg.SenderName) ? "" : $"  {msg.SenderName}";
            stack.Children.Add(Theme.MakeLabel($"#{msg.Id}{sender}  ·  {msg.Date.ToLocalTime():yyyy-MM-dd HH:mm}", 11.5, Theme.TextMuted));
            if (!string.IsNullOrWhiteSpace(msg.Text))
            {
                stack.Children.Add(new TextBlock
                {
                    Text = msg.Text,
                    Foreground = Theme.TextPrimary,
                    TextWrapping = TextWrapping.Wrap,
                    FontSize = 13,
                    Margin = new Thickness(0, 4, 0, 4)
                });
            }
            if (msg.Media != null)
            {
                var capturedMedia = msg.Media;
                if (capturedMedia.MessageId <= 0) capturedMedia.MessageId = msg.Id;
                if (capturedMedia.ChatId == 0) capturedMedia.ChatId = chat.Id;
                var key = capturedMedia.UniqueKey;

                var mediaBar = new DockPanel { Margin = new Thickness(0, 6, 0, 0) };
                var cb = new CheckBox
                {
                    IsChecked = _convCheckedMedia.ContainsKey(key),
                    Content = "勾选",
                    Foreground = Theme.TextSecondary,
                    VerticalAlignment = VerticalAlignment.Center,
                    Margin = new Thickness(0, 0, 10, 0)
                };
                cb.Click += (_, _) =>
                {
                    if (cb.IsChecked == true) _convCheckedMedia[key] = capturedMedia;
                    else _convCheckedMedia.Remove(key);
                    if (_convBatchDownloadBtn != null)
                        _convBatchDownloadBtn.Content = $"⬇ 批量下载已选 ({_convCheckedMedia.Count})…";
                };
                DockPanel.SetDock(cb, Dock.Left);
                mediaBar.Children.Add(cb);

                var dlBtn = Theme.MakeButton("⬇ 新建下载…", "primary", new Thickness(10, 4, 10, 4));
                dlBtn.Click += async (_, _) =>
                {
                    await OpenNewDownloadModalAsync(chat.Id, new List<MediaItem> { capturedMedia });
                };
                DockPanel.SetDock(dlBtn, Dock.Right);
                mediaBar.Children.Add(dlBtn);

                var infoRow = new WrapPanel { VerticalAlignment = VerticalAlignment.Center };
                infoRow.Children.Add(Theme.MakeLabel($"📎 {capturedMedia.DisplayName}  ({Formatters.Bytes(capturedMedia.Size)})", 12.5, Theme.AccentHover, bold: true));
                if (capturedMedia.Downloaded)
                {
                    var donePill = Theme.MakePill("✓ 已下载", Theme.SuccessSoft, Theme.Success);
                    donePill.Margin = new Thickness(8, 0, 0, 0);
                    infoRow.Children.Add(donePill);
                }
                mediaBar.Children.Add(infoRow);
                stack.Children.Add(mediaBar);
            }
            _messageListPanel.Children.Add(Theme.MakeCard(stack, new Thickness(12, 9, 12, 9), new Thickness(0, 0, 0, 8)));
        }
    }

    // ═══════════════════ VIEW 4: MEDIA SEARCH & BATCH DOWNLOAD ═══════════════════
    private string GetMediaChatPickerButtonText()
    {
        if (_mediaAllChats)
            return $"💬 对话筛选：全部对话 ({_chats.Count}) ▾";
        if (_mediaCheckedChatIds.Count == 1)
        {
            var id = _mediaCheckedChatIds.First();
            var title = _chats.FirstOrDefault(x => x.Id == id)?.DisplayTitle ?? $"会话 #{id}";
            return $"💬 对话：{title} ▾";
        }
        if (_mediaCheckedChatIds.Count > 1)
            return $"💬 对话：已勾选 {_mediaCheckedChatIds.Count} 个对话 ▾";
        return "💬 点击勾选要检索的对话 ▾";
    }

    private UIElement BuildMediaSearchView()
    {
        var grid = new Grid { Margin = new Thickness(18) };
        grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        grid.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });

        if (!_mediaAllChats && _mediaCheckedChatIds.Count == 0)
        {
            if (_selectedChat != null)
                _mediaCheckedChatIds.Add(_selectedChat.Id);
            else if (_chats.Count > 0)
                _mediaAllChats = true;
        }

        // Filter row
        var filterWrap = new WrapPanel { Margin = new Thickness(0, 0, 0, 10) };

        _mediaChatPickerBtn = Theme.MakeButton(GetMediaChatPickerButtonText(), "active-pill", new Thickness(12, 6, 12, 6));
        _mediaChatPickerBtn.MaxWidth = 280;
        _mediaChatPickerBtn.Margin = new Thickness(0, 0, 8, 6);

        var chatPopup = new Popup
        {
            PlacementTarget = _mediaChatPickerBtn,
            Placement = PlacementMode.Bottom,
            StaysOpen = false,
            AllowsTransparency = true
        };
        var popBorder = new Border
        {
            Width = 360,
            Background = Theme.BgCard,
            BorderBrush = Theme.BorderSubtle,
            BorderThickness = new Thickness(1),
            CornerRadius = new CornerRadius(10),
            Padding = new Thickness(12)
        };
        var popStack = new StackPanel();
        var popSearch = Theme.MakeTextBox("搜索群组/频道名称…");
        popSearch.Margin = new Thickness(0, 0, 0, 8);
        popStack.Children.Add(popSearch);

        var popActionRow = new WrapPanel { Margin = new Thickness(0, 0, 0, 8) };
        var popAllBtn = Theme.MakeButton("全选全部对话", padding: new Thickness(9, 4, 9, 4));
        popAllBtn.Margin = new Thickness(0, 0, 6, 0);
        var popCurBtn = Theme.MakeButton("仅当前会话", padding: new Thickness(9, 4, 9, 4));
        popCurBtn.Margin = new Thickness(0, 0, 6, 0);
        var popClearBtn = Theme.MakeButton("清空", padding: new Thickness(9, 4, 9, 4));
        popActionRow.Children.Add(popAllBtn);
        popActionRow.Children.Add(popCurBtn);
        popActionRow.Children.Add(popClearBtn);
        popStack.Children.Add(popActionRow);

        var popListPanel = new StackPanel();
        var popScroll = new ScrollViewer
        {
            MaxHeight = 250,
            VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            Content = popListPanel,
            Margin = new Thickness(0, 0, 0, 8)
        };
        popStack.Children.Add(popScroll);

        var popFoot = new DockPanel();
        var popApplyBtn = Theme.MakeButton("✓ 应用对话筛选", "primary", new Thickness(12, 5, 12, 5));
        DockPanel.SetDock(popApplyBtn, Dock.Right);
        var popCountLabel = Theme.MakeLabel("", 12, Theme.TextSecondary);
        popCountLabel.VerticalAlignment = VerticalAlignment.Center;
        popFoot.Children.Add(popApplyBtn);
        popFoot.Children.Add(popCountLabel);
        popStack.Children.Add(popFoot);
        popBorder.Child = popStack;
        chatPopup.Child = popBorder;

        var pendingIds = new HashSet<long>();
        bool pendingAll = false;

        void RenderPopupChats()
        {
            popListPanel.Children.Clear();
            var kw = popSearch.Text.Trim();
            var list = string.IsNullOrEmpty(kw)
                ? _chats
                : _chats.Where(c => c.DisplayTitle.Contains(kw, StringComparison.OrdinalIgnoreCase) || c.Username.Contains(kw, StringComparison.OrdinalIgnoreCase)).ToList();
            if (list.Count == 0)
            {
                popListPanel.Children.Add(Theme.MakeLabel(_chats.Count == 0 ? "请先在「对话浏览」同步会话列表" : "没有匹配的对话", 12, Theme.TextMuted));
            }
            foreach (var c in list)
            {
                var chk = new CheckBox
                {
                    Content = $"[{c.KindLabel}] {c.DisplayTitle}",
                    Foreground = Theme.TextPrimary,
                    IsChecked = pendingAll || pendingIds.Contains(c.Id),
                    Margin = new Thickness(2, 4, 2, 4)
                };
                var captured = c;
                chk.Click += (_, _) =>
                {
                    if (pendingAll)
                    {
                        pendingAll = false;
                        pendingIds.Clear();
                        foreach (var item in _chats) pendingIds.Add(item.Id);
                    }
                    if (chk.IsChecked == true) pendingIds.Add(captured.Id);
                    else pendingIds.Remove(captured.Id);
                    if (_chats.Count > 1 && pendingIds.Count == _chats.Count) pendingAll = true;
                    popCountLabel.Text = pendingAll ? $"已全选全部 {_chats.Count} 个对话" : $"已勾选 {pendingIds.Count} 个对话";
                };
                popListPanel.Children.Add(chk);
            }
            popCountLabel.Text = pendingAll ? $"已全选全部 {_chats.Count} 个对话" : $"已勾选 {pendingIds.Count} 个对话";
        }

        _mediaChatPickerBtn.Click += (_, _) =>
        {
            pendingAll = _mediaAllChats;
            pendingIds.Clear();
            foreach (var id in _mediaCheckedChatIds) pendingIds.Add(id);
            RenderPopupChats();
            chatPopup.IsOpen = true;
        };
        popSearch.TextChanged += (_, _) => RenderPopupChats();
        popAllBtn.Click += (_, _) => { pendingAll = true; pendingIds.Clear(); RenderPopupChats(); };
        popCurBtn.Click += (_, _) =>
        {
            pendingAll = false;
            pendingIds.Clear();
            if (_selectedChat != null) pendingIds.Add(_selectedChat.Id);
            else if (_chats.Count > 0) pendingIds.Add(_chats[0].Id);
            RenderPopupChats();
        };
        popClearBtn.Click += (_, _) => { pendingAll = false; pendingIds.Clear(); RenderPopupChats(); };
        popApplyBtn.Click += async (_, _) =>
        {
            if (!pendingAll && pendingIds.Count == 0)
            {
                MessageBox.Show(this, "请至少勾选 1 个对话，或点击「全选全部对话」。", "提示");
                return;
            }
            _mediaAllChats = pendingAll;
            _mediaCheckedChatIds.Clear();
            if (!pendingAll)
            {
                foreach (var id in pendingIds) _mediaCheckedChatIds.Add(id);
                if (_mediaCheckedChatIds.Count == 1)
                    _selectedChat = _chats.FirstOrDefault(x => x.Id == _mediaCheckedChatIds.First()) ?? _selectedChat;
            }
            if (_mediaChatPickerBtn != null) _mediaChatPickerBtn.Content = GetMediaChatPickerButtonText();
            chatPopup.IsOpen = false;

            var syncTargets = _mediaAllChats ? _chats.Take(3).Select(c => c.Id) : _mediaCheckedChatIds.Take(5);
            foreach (var cid in syncTargets) _ = _client.TriggerChatMediaSyncAsync(_localAccountId, cid);
            await LoadMediaPageAsync(reset: true);
        };

        _mediaSearchBox = Theme.MakeTextBox("按文件名或消息关键词筛选…", 210);
        _mediaSearchBox.Margin = new Thickness(0, 0, 8, 6);
        _mediaSearchBox.KeyDown += async (_, e) =>
        {
            if (e.Key == Key.Enter) await LoadMediaPageAsync(reset: true);
        };

        _mediaTypeCombo = new ComboBox { Width = 105, Margin = new Thickness(0, 0, 8, 6), Padding = new Thickness(8, 5, 8, 5) };
        _mediaTypeCombo.Items.Add(new ComboBoxItem { Content = "全部类型", Tag = "all", IsSelected = true });
        _mediaTypeCombo.Items.Add(new ComboBoxItem { Content = "视频", Tag = "video" });
        _mediaTypeCombo.Items.Add(new ComboBoxItem { Content = "图片", Tag = "photo" });
        _mediaTypeCombo.Items.Add(new ComboBoxItem { Content = "音频", Tag = "audio" });
        _mediaTypeCombo.Items.Add(new ComboBoxItem { Content = "文档", Tag = "document" });

        _mediaHideDownloadedChk = new CheckBox
        {
            Content = "过滤已下载",
            Foreground = Theme.TextPrimary,
            FontWeight = FontWeights.SemiBold,
            VerticalAlignment = VerticalAlignment.Center,
            Margin = new Thickness(4, 0, 10, 6)
        };

        _mediaStatusCombo = new ComboBox { Width = 110, Margin = new Thickness(0, 0, 8, 6), Padding = new Thickness(8, 5, 8, 5) };
        _mediaStatusCombo.Items.Add(new ComboBoxItem { Content = "全部状态", Tag = "", IsSelected = true });
        _mediaStatusCombo.Items.Add(new ComboBoxItem { Content = "仅未下载", Tag = "false" });
        _mediaStatusCombo.Items.Add(new ComboBoxItem { Content = "仅已下载", Tag = "true" });

        bool syncingStatusControls = false;
        _mediaHideDownloadedChk.Click += async (_, _) =>
        {
            if (syncingStatusControls) return;
            syncingStatusControls = true;
            _mediaStatusCombo.SelectedIndex = _mediaHideDownloadedChk.IsChecked == true ? 1 : 0;
            syncingStatusControls = false;
            await LoadMediaPageAsync(reset: true);
        };
        _mediaStatusCombo.SelectionChanged += async (_, _) =>
        {
            if (syncingStatusControls || !IsLoaded) return;
            syncingStatusControls = true;
            var tag = (_mediaStatusCombo.SelectedItem as ComboBoxItem)?.Tag?.ToString() ?? "";
            _mediaHideDownloadedChk.IsChecked = tag == "false";
            syncingStatusControls = false;
            await LoadMediaPageAsync(reset: true);
        };
        _mediaTypeCombo.SelectionChanged += async (_, _) =>
        {
            if (!IsLoaded) return;
            await LoadMediaPageAsync(reset: true);
        };

        var searchBtn = Theme.MakeButton("🔍 搜索媒体", "primary");
        searchBtn.Margin = new Thickness(0, 0, 8, 6);
        searchBtn.Click += async (_, _) => await LoadMediaPageAsync(reset: true);

        filterWrap.Children.Add(_mediaChatPickerBtn);
        filterWrap.Children.Add(chatPopup);
        filterWrap.Children.Add(_mediaSearchBox);
        filterWrap.Children.Add(_mediaTypeCombo);
        filterWrap.Children.Add(_mediaHideDownloadedChk);
        filterWrap.Children.Add(_mediaStatusCombo);
        filterWrap.Children.Add(searchBtn);
        Grid.SetRow(filterWrap, 0);
        grid.Children.Add(filterWrap);

        // Batch bar
        var batchDock = new DockPanel { Margin = new Thickness(0, 0, 0, 10) };
        var batchBtns = new StackPanel { Orientation = Orientation.Horizontal };
        var checkUndownloadedBtn = Theme.MakeButton("全选当前未下载");
        checkUndownloadedBtn.Margin = new Thickness(0, 0, 8, 0);
        checkUndownloadedBtn.Click += (_, _) =>
        {
            foreach (var m in _mediaItems)
            {
                if (!m.Downloaded) _checkedMediaMap[m.UniqueKey] = m;
            }
            RenderMediaRows();
        };
        var checkAllBtn = Theme.MakeButton("全选当前列表");
        checkAllBtn.Margin = new Thickness(0, 0, 8, 0);
        checkAllBtn.Click += (_, _) =>
        {
            foreach (var m in _mediaItems) _checkedMediaMap[m.UniqueKey] = m;
            RenderMediaRows();
        };
        var uncheckBtn = Theme.MakeButton("清空勾选");
        uncheckBtn.Margin = new Thickness(0, 0, 8, 0);
        uncheckBtn.Click += (_, _) => { _checkedMediaMap.Clear(); RenderMediaRows(); };

        var batchDlBtn = Theme.MakeButton("⬇ 批量新建下载…", "primary");
        batchDlBtn.Click += async (_, _) =>
        {
            var chosen = _checkedMediaMap.Values.ToList();
            if (chosen.Count == 0)
            {
                MessageBox.Show(this, "请先勾选至少一个媒体文件。", "提示", MessageBoxButton.OK, MessageBoxImage.Information);
                return;
            }
            long fallbackChatId = chosen[0].ChatId != 0 ? chosen[0].ChatId : (_selectedChat?.Id ?? 0);
            await OpenNewDownloadModalAsync(fallbackChatId, chosen);
        };
        batchBtns.Children.Add(checkUndownloadedBtn);
        batchBtns.Children.Add(checkAllBtn);
        batchBtns.Children.Add(uncheckBtn);
        batchBtns.Children.Add(batchDlBtn);
        DockPanel.SetDock(batchBtns, Dock.Right);

        _mediaSummaryText = Theme.MakeLabel("请选择对话并检索媒体", 13, Theme.TextSecondary);
        batchDock.Children.Add(_mediaSummaryText);
        Grid.SetRow(batchDock, 1);
        grid.Children.Add(batchDock);

        _mediaRowsPanel = new StackPanel();
        var scroll = new ScrollViewer { VerticalScrollBarVisibility = ScrollBarVisibility.Auto, Content = _mediaRowsPanel };
        Grid.SetRow(scroll, 2);
        grid.Children.Add(scroll);

        _ = LoadMediaPageAsync(reset: true);
        return grid;
    }

    private async Task LoadMediaPageAsync(bool reset)
    {
        if (!_mediaAllChats && _mediaCheckedChatIds.Count == 0)
        {
            if (_mediaSummaryText != null) _mediaSummaryText.Text = "请点击左上角「对话」勾选至少一个会话进行检索";
            return;
        }
        if (reset)
        {
            _mediaOffset = 0;
            _mediaItems.Clear();
        }
        var q = _mediaSearchBox?.Text.Trim() ?? "";
        var typeTag = (_mediaTypeCombo?.SelectedItem as ComboBoxItem)?.Tag?.ToString() ?? "all";
        var dlTag = (_mediaStatusCombo?.SelectedItem as ComboBoxItem)?.Tag?.ToString() ?? "";

        try
        {
            IReadOnlyCollection<long>? chatFilter = _mediaAllChats ? null : _mediaCheckedChatIds;
            var page = await _client.GetMediaMultiChatAsync(_localAccountId, chatFilter, q, typeTag, dlTag, _mediaOffset, 60);
            _mediaTotal = page.Total;
            _mediaItems.AddRange(page.Items);
            _mediaOffset = _mediaItems.Count;
            RenderMediaRows();
        }
        catch (Exception ex)
        {
            if (_mediaSummaryText != null) _mediaSummaryText.Text = $"加载媒体失败：{ex.Message}";
        }
    }

    private void RenderMediaRows()
    {
        if (_mediaRowsPanel == null) return;
        _mediaRowsPanel.Children.Clear();
        bool showChatBadge = _mediaAllChats || _mediaCheckedChatIds.Count > 1;
        if (_mediaSummaryText != null)
            _mediaSummaryText.Text = $"已加载 {_mediaItems.Count} / 共 {_mediaTotal} 个媒体  ·  已勾选 {_checkedMediaMap.Count} 个";

        foreach (var item in _mediaItems)
        {
            var row = new DockPanel();
            var key = item.UniqueKey;
            var cb = new CheckBox
            {
                IsChecked = _checkedMediaMap.ContainsKey(key),
                VerticalAlignment = VerticalAlignment.Center,
                Margin = new Thickness(0, 0, 10, 0)
            };
            var captured = item;
            cb.Click += (_, _) =>
            {
                if (cb.IsChecked == true) _checkedMediaMap[key] = captured;
                else _checkedMediaMap.Remove(key);
                if (_mediaSummaryText != null)
                    _mediaSummaryText.Text = $"已加载 {_mediaItems.Count} / 共 {_mediaTotal} 个媒体  ·  已勾选 {_checkedMediaMap.Count} 个";
            };
            DockPanel.SetDock(cb, Dock.Left);
            row.Children.Add(cb);

            var dlBtn = Theme.MakeButton("⬇ 下载", "primary", new Thickness(10, 4, 10, 4));
            dlBtn.Click += async (_, _) => await OpenNewDownloadModalAsync(captured.ChatId, new List<MediaItem> { captured });
            DockPanel.SetDock(dlBtn, Dock.Right);
            row.Children.Add(dlBtn);

            var infoStack = new StackPanel();
            var line1 = new WrapPanel { VerticalAlignment = VerticalAlignment.Center };
            line1.Children.Add(Theme.MakePill(string.IsNullOrEmpty(captured.MediaType) ? "FILE" : captured.MediaType.ToUpperInvariant(), Theme.BgElevated, Theme.AccentHover));
            if (showChatBadge)
            {
                var chatName = !string.IsNullOrWhiteSpace(captured.ChatTitle)
                    ? captured.ChatTitle
                    : (_chats.FirstOrDefault(c => c.Id == captured.ChatId)?.DisplayTitle ?? $"会话 #{captured.ChatId}");
                var chatPill = Theme.MakePill($"💬 {chatName}", Theme.BgElevated, Theme.TextSecondary);
                chatPill.Margin = new Thickness(6, 0, 0, 0);
                line1.Children.Add(chatPill);
            }
            if (captured.Downloaded)
            {
                var donePill = Theme.MakePill("✓ 已下载", Theme.SuccessSoft, Theme.Success);
                donePill.Margin = new Thickness(6, 0, 0, 0);
                line1.Children.Add(donePill);
            }
            var nameBlock = Theme.MakeLabel($"  {captured.DisplayName}", 13.5, Theme.TextPrimary, bold: true);
            line1.Children.Add(nameBlock);
            infoStack.Children.Add(line1);
            infoStack.Children.Add(Theme.MakeLabel(
                $"{Formatters.Bytes(captured.Size)}   ·   {captured.Date.ToLocalTime():yyyy-MM-dd HH:mm}   ·   消息 #{captured.MessageId}",
                12, Theme.TextSecondary));
            row.Children.Add(infoStack);

            _mediaRowsPanel.Children.Add(Theme.MakeCard(row, new Thickness(12, 8, 12, 8), new Thickness(0, 0, 0, 6)));
        }

        if (_mediaItems.Count < _mediaTotal)
        {
            var moreBtn = Theme.MakeButton($"加载更多媒体（已加载 {_mediaItems.Count} / {_mediaTotal}）…");
            moreBtn.HorizontalAlignment = HorizontalAlignment.Center;
            moreBtn.Margin = new Thickness(0, 8, 0, 16);
            moreBtn.Click += async (_, _) => await LoadMediaPageAsync(reset: false);
            _mediaRowsPanel.Children.Add(moreBtn);
        }
    }

    // ═══════════════════ VIEW 5: REMOTE INTERCONNECT (双向互联) ═══════════════════
    private UIElement BuildRemoteInterconnectView()
    {
        var stack = new StackPanel { Margin = new Thickness(18) };

        // Section 1: Nodes I control (Local + Paired fnOS / Windows)
        var outStack = new StackPanel();
        var outHead = new DockPanel { Margin = new Thickness(0, 0, 0, 12) };
        var addNodeBtn = Theme.MakeButton("+ 关联远程飞牛 NAS / Windows 电脑", "primary");
        addNodeBtn.Click += async (_, _) => await OpenPairRemoteDialogAsync();
        DockPanel.SetDock(addNodeBtn, Dock.Right);
        outHead.Children.Add(addNodeBtn);
        outHead.Children.Add(Theme.MakeLabel("工作节点切换（本机与远程飞牛/电脑随时自由切换）", 15, Theme.TextPrimary, bold: true));
        outStack.Children.Add(outHead);

        var allNodes = new List<NodeProfile> { _localProfile };
        allNodes.AddRange(_settings.RemoteNodes);
        foreach (var node in allNodes)
        {
            bool active = node.Id == _client.Profile.Id;
            var row = new DockPanel();
            var rightBtns = new StackPanel { Orientation = Orientation.Horizontal };
            var switchBtn = Theme.MakeButton(active ? "✓ 当前正在使用" : "切换至此节点", active ? "active-pill" : "primary");
            var captured = node;
            switchBtn.Click += async (_, _) =>
            {
                await SwitchActiveNodeAsync(captured);
                RebuildActiveView();
            };
            rightBtns.Children.Add(switchBtn);

            if (!node.IsLocal)
            {
                var unlinkBtn = Theme.MakeButton("解除关联", "danger");
                unlinkBtn.Margin = new Thickness(8, 0, 0, 0);
                unlinkBtn.Click += async (_, _) =>
                {
                    _settings.RemoteNodes.RemoveAll(n => n.Id == captured.Id);
                    if (_settings.ActiveNodeId == captured.Id) _settings.ActiveNodeId = "local";
                    _settings.Save();
                    if (_client.Profile.Id == captured.Id)
                        await SwitchActiveNodeAsync(_localProfile);
                    else
                        RenderNodeSwitcher();
                    RebuildActiveView();
                };
                rightBtns.Children.Add(unlinkBtn);
            }
            DockPanel.SetDock(rightBtns, Dock.Right);
            row.Children.Add(rightBtns);

            var desc = new StackPanel();
            desc.Children.Add(Theme.MakeLabel(node.DisplayLabel, 14, Theme.TextPrimary, bold: true));
            desc.Children.Add(Theme.MakeLabel(node.IsLocal ? $"本机独立高速下载引擎 ({node.BaseUrl})" : $"远程地址：{node.BaseUrl}", 12, Theme.TextSecondary));
            row.Children.Add(desc);
            outStack.Children.Add(Theme.MakeCard(row, new Thickness(12, 10, 12, 10), new Thickness(0, 0, 0, 8)));
        }
        stack.Children.Add(Theme.MakeCard(outStack));

        // Section 2: Allow Android / other PC to remotely control THIS Windows PC
        var hostStack = new StackPanel();
        hostStack.Children.Add(Theme.MakeLabel("允许 Android 手机或其他设备远程操作本机 Windows", 15, Theme.TextPrimary, bold: true));
        hostStack.Children.Add(new TextBlock
        {
            Text = "开启后，您的 Android 客户端可以像关联飞牛一样直接关联这台 Windows 电脑，在手机上远程选片并下载到电脑硬盘。",
            Foreground = Theme.TextSecondary,
            FontSize = 12.5,
            Margin = new Thickness(0, 4, 0, 12)
        });

        var toggleRow = new StackPanel { Orientation = Orientation.Horizontal, Margin = new Thickness(0, 0, 0, 10) };
        var enableRemoteChk = new CheckBox
        {
            Content = "开启本机远程被控 API 服务",
            Foreground = Theme.TextPrimary,
            IsChecked = _settings.EnableRemoteHost,
            VerticalAlignment = VerticalAlignment.Center,
            Margin = new Thickness(0, 0, 16, 0)
        };
        toggleRow.Children.Add(enableRemoteChk);
        toggleRow.Children.Add(Theme.MakeLabel("监听端口：", 12.5, Theme.TextSecondary));
        var portBox = Theme.MakeTextBox("", 90);
        portBox.Text = _settings.RemoteHostPort.ToString();
        portBox.Margin = new Thickness(6, 0, 12, 0);
        toggleRow.Children.Add(portBox);

        var applyHostBtn = Theme.MakeButton("应用并重启本机监听", "primary");
        applyHostBtn.Click += async (_, _) =>
        {
            if (!int.TryParse(portBox.Text.Trim(), out int p) || p < 1024 || p > 65535)
            {
                MessageBox.Show(this, "端口号需在 1024–65535 之间。", "提示");
                return;
            }
            _settings.EnableRemoteHost = enableRemoteChk.IsChecked == true;
            _settings.RemoteHostPort = p;
            _settings.Save();
            await _localEngine.StartOrRestartAsync(_settings);
            _localProfile.BaseUrl = _localEngine.BaseUrl;
            if (_client.Profile.IsLocal)
            {
                _client.Dispose();
                _client = new TeldeckApiClient(_localProfile);
            }
            RebuildActiveView();
        };
        toggleRow.Children.Add(applyHostBtn);
        hostStack.Children.Add(toggleRow);

        if (_settings.EnableRemoteHost)
        {
            var urls = LocalEngineHost.GetLanRemoteEndpoints(_settings.RemoteHostPort);
            var urlText = urls.Count > 0 ? string.Join("   或   ", urls) : $"http://<本机局域网IP>:{_settings.RemoteHostPort}";
            hostStack.Children.Add(Theme.MakeLabel($"📡 手机端填写的本机连接地址：{urlText}", 13, Theme.Success, bold: true));

            var pairCodeBox = Theme.MakeTextBox("点击右侧按钮生成 5 分钟一次性配对码", 260);
            pairCodeBox.IsReadOnly = true;
            pairCodeBox.FontWeight = FontWeights.Bold;
            var genCodeBtn = Theme.MakeButton("🔑 生成本机一次性配对码", "primary");
            genCodeBtn.Margin = new Thickness(10, 0, 8, 0);
            var copyCodeBtn = Theme.MakeButton("复制配对码");
            genCodeBtn.Click += async (_, _) =>
            {
                try
                {
                    using var localCli = new TeldeckApiClient(_localProfile);
                    var accounts = await localCli.GetLocalAccountsAsync();
                    if (accounts.Count == 0)
                    {
                        MessageBox.Show(this, "请先在「系统设置」中登录本机 Telegram 账号后再生成配对码。", "提示");
                        return;
                    }
                    var pairing = await localCli.CreateLocalPairingCodeAsync(_localAccountId ?? accounts[0].Id);
                    pairCodeBox.Text = pairing.Code;
                }
                catch (Exception ex)
                {
                    MessageBox.Show(this, ex.Message, "生成配对码失败", MessageBoxButton.OK, MessageBoxImage.Warning);
                }
            };
            copyCodeBtn.Click += (_, _) =>
            {
                if (!string.IsNullOrEmpty(pairCodeBox.Text))
                    Clipboard.SetText(pairCodeBox.Text);
            };

            var codeRow = new StackPanel { Orientation = Orientation.Horizontal, Margin = new Thickness(0, 10, 0, 12) };
            codeRow.Children.Add(pairCodeBox);
            codeRow.Children.Add(genCodeBtn);
            codeRow.Children.Add(copyCodeBtn);
            hostStack.Children.Add(codeRow);
        }

        // List of phones paired to THIS Windows PC
        var pairedDevicesPanel = new StackPanel { Margin = new Thickness(0, 6, 0, 0) };
        hostStack.Children.Add(pairedDevicesPanel);
        _ = LoadLocalPairedDevicesIntoAsync(pairedDevicesPanel);

        stack.Children.Add(Theme.MakeCard(hostStack));
        return new ScrollViewer { VerticalScrollBarVisibility = ScrollBarVisibility.Auto, Content = stack };
    }

    private async Task LoadLocalPairedDevicesIntoAsync(StackPanel panel)
    {
        try
        {
            using var localCli = new TeldeckApiClient(_localProfile);
            var devices = await localCli.GetLocalPairedDevicesAsync();
            panel.Children.Clear();
            panel.Children.Add(Theme.MakeLabel($"已授权连接本机的远程设备 ({devices.Count})", 13, Theme.TextSecondary, bold: true));
            foreach (var dev in devices)
            {
                var row = new DockPanel { Margin = new Thickness(0, 6, 0, 0) };
                var revokeBtn = Theme.MakeButton("吊销权限", "danger", new Thickness(9, 4, 9, 4));
                var captured = dev;
                revokeBtn.Click += async (_, _) =>
                {
                    using var cli = new TeldeckApiClient(_localProfile);
                    await cli.RevokeLocalPairedDeviceAsync(captured.Id);
                    await LoadLocalPairedDevicesIntoAsync(panel);
                };
                DockPanel.SetDock(revokeBtn, Dock.Right);
                row.Children.Add(revokeBtn);
                row.Children.Add(Theme.MakeLabel($"📱 {dev.Name}  ·  账号 {dev.AccountId}  ·  最近活跃 {dev.LastSeen.ToLocalTime():MM-dd HH:mm}", 12.5, Theme.TextPrimary));
                panel.Children.Add(row);
            }
        }
        catch { }
    }

    // ═══════════════════ VIEW 6: SETTINGS ═══════════════════
    private UIElement BuildSettingsView()
    {
        var stack = new StackPanel { Margin = new Thickness(18) };

        // 1. Default Download Directory Card
        var dirStack = new StackPanel();
        dirStack.Children.Add(Theme.MakeLabel(
            _client.Profile.IsLocal ? "本机默认下载目录（自由选择任意盘符与系统文件夹）" : $"远程节点 [{_client.Profile.Name}] 默认保存子目录",
            15, Theme.TextPrimary, bold: true));
        var dirRow = new DockPanel { Margin = new Thickness(0, 10, 0, 6) };
        var pickBtn = Theme.MakeButton(_client.Profile.IsLocal ? "📁 浏览选择任意文件夹…" : "📁 选择远程目录…", "primary");
        pickBtn.Margin = new Thickness(8, 0, 0, 0);
        DockPanel.SetDock(pickBtn, Dock.Right);
        var dirDisplayBox = Theme.MakeTextBox();
        dirDisplayBox.IsReadOnly = true;
        dirDisplayBox.Text = _sbDirText.Text;
        pickBtn.Click += async (_, _) =>
        {
            await ChooseDefaultDirectoryAsync();
            dirDisplayBox.Text = _sbDirText.Text;
        };
        dirRow.Children.Add(pickBtn);
        dirRow.Children.Add(dirDisplayBox);
        dirStack.Children.Add(dirRow);

        var trayChk = new CheckBox
        {
            Content = "点击窗口关闭按钮时最小化到系统托盘（保持后台下载不中断）",
            Foreground = Theme.TextSecondary,
            IsChecked = _settings.MinimizeToTray,
            Margin = new Thickness(0, 6, 0, 0)
        };
        trayChk.Click += (_, _) => { _settings.MinimizeToTray = trayChk.IsChecked == true; _settings.Save(); };
        dirStack.Children.Add(trayChk);
        stack.Children.Add(Theme.MakeCard(dirStack));

        // 2. High-Speed Download Tuning Card (Works on BOTH Local & Remote!)
        var tuneStack = new StackPanel();
        tuneStack.Children.Add(Theme.MakeLabel($"高速下载性能调优（当前作用于：{_client.Profile.DisplayLabel}）", 15, Theme.TextPrimary, bold: true));
        var tuneRow = new WrapPanel { Margin = new Thickness(0, 10, 0, 0) };
        tuneRow.Children.Add(Theme.MakeLabel("同时下载文件数 (1-8)：", 12.5, Theme.TextSecondary));
        var concBox = Theme.MakeTextBox("", 65); concBox.Text = "2"; concBox.Margin = new Thickness(4, 0, 16, 0);
        tuneRow.Children.Add(concBox);

        tuneRow.Children.Add(Theme.MakeLabel("单文件并行分片数 (1-16)：", 12.5, Theme.TextSecondary));
        var parBox = Theme.MakeTextBox("", 65); parBox.Text = "4"; parBox.Margin = new Thickness(4, 0, 16, 0);
        tuneRow.Children.Add(parBox);

        tuneRow.Children.Add(Theme.MakeLabel("全局限速 (MiB/s，0 为不限速)：", 12.5, Theme.TextSecondary));
        var speedBox = Theme.MakeTextBox("", 80); speedBox.Text = "0"; speedBox.Margin = new Thickness(4, 0, 16, 0);
        tuneRow.Children.Add(speedBox);

        var saveTuneBtn = Theme.MakeButton("应用下载调优", "primary");
        tuneRow.Children.Add(saveTuneBtn);
        tuneStack.Children.Add(tuneRow);
        stack.Children.Add(Theme.MakeCard(tuneStack));

        _ = Task.Run(async () =>
        {
            try
            {
                var cur = await _client.GetDownloadSettingsAsync();
                Dispatcher.Invoke(() =>
                {
                    concBox.Text = cur.MaxConcurrent.ToString();
                    parBox.Text = cur.Parallel.ToString();
                    speedBox.Text = cur.GlobalSpeedLimit > 0 ? (cur.GlobalSpeedLimit / 1048576.0).ToString("0.#") : "0";
                });
            }
            catch { }
        });

        saveTuneBtn.Click += async (_, _) =>
        {
            if (!int.TryParse(concBox.Text, out int c) || !int.TryParse(parBox.Text, out int p) || !double.TryParse(speedBox.Text, out double mb))
            {
                MessageBox.Show(this, "请输入有效的数字参数。", "提示");
                return;
            }
            try
            {
                await _client.SaveDownloadSettingsAsync(new DownloadTuningSettings
                {
                    MaxConcurrent = Math.Clamp(c, 1, 8),
                    Parallel = Math.Clamp(p, 1, 16),
                    GlobalSpeedLimit = mb <= 0 ? 0 : (long)(mb * 1048576)
                });
                await RefreshSnapshotAndDownloadsAsync();
                MessageBox.Show(this, "下载性能配置已生效！", "成功");
            }
            catch (Exception ex) { MessageBox.Show(this, ex.Message, "保存失败"); }
        };

        if (!_client.Profile.IsLocal)
        {
            stack.Children.Add(Theme.MakeCard(Theme.MakeLabel(
                $"提示：当前处于远程节点 [{_client.Profile.Name}] 模式。如需配置本机 Windows 的 Telegram 账号或本机代理，请点击顶部切换回「💻 本机」。",
                13, Theme.AccentHover)));
            return new ScrollViewer { VerticalScrollBarVisibility = ScrollBarVisibility.Auto, Content = stack };
        }

        // 3. Local Application Proxy Card
        var proxyStack = new StackPanel();
        var proxyHead = new DockPanel();
        var proxyRouteBadge = Theme.MakeLabel("当前路由：读取中…", 12.5, Theme.AccentHover, bold: true);
        proxyRouteBadge.HorizontalAlignment = HorizontalAlignment.Right;
        DockPanel.SetDock(proxyRouteBadge, Dock.Right);
        proxyHead.Children.Add(proxyRouteBadge);
        proxyHead.Children.Add(Theme.MakeLabel("本机应用级代理 (SOCKS5 / HTTP)", 15, Theme.TextPrimary, bold: true));
        proxyStack.Children.Add(proxyHead);

        var addProxyRow = new WrapPanel { Margin = new Thickness(0, 10, 0, 8) };
        var proxyNameBox = Theme.MakeTextBox("例如 Clash / V2Ray", 140);
        var proxyUrlBox = Theme.MakeTextBox("例如 socks5://192.168.1.100:7890 或 http://127.0.0.1:7890", 380);
        var addProxyBtn = Theme.MakeButton("+ 添加并启用代理", "primary");
        addProxyBtn.VerticalAlignment = VerticalAlignment.Bottom;
        addProxyBtn.Margin = new Thickness(0, 0, 8, 8);
        var directBtn = Theme.MakeButton("切回直连模式");
        directBtn.VerticalAlignment = VerticalAlignment.Bottom;
        directBtn.Margin = new Thickness(0, 0, 0, 8);

        addProxyRow.Children.Add(Theme.LabeledField("代理备注名称（可选）", proxyNameBox));
        addProxyRow.Children.Add(Theme.LabeledField("代理地址（支持 socks5:// 或 http://）", proxyUrlBox));
        addProxyRow.Children.Add(addProxyBtn);
        addProxyRow.Children.Add(directBtn);
        proxyStack.Children.Add(addProxyRow);

        var proxyListPanel = new StackPanel();
        proxyStack.Children.Add(proxyListPanel);
        stack.Children.Add(Theme.MakeCard(proxyStack));

        async Task ReloadProxiesAsync()
        {
            try
            {
                var env = await _client.GetLocalProxiesAsync();
                proxyRouteBadge.Text = env.State switch
                {
                    "enabled" or "proxy" => "● 当前路由：已启用应用代理",
                    "direct" => "○ 当前路由：直连模式（不使用代理）",
                    "disconnected" => "⚠ 当前路由：代理已断开",
                    _ => $"当前路由：{env.State}"
                };
                proxyRouteBadge.Foreground = (env.State == "enabled" || env.State == "proxy") ? Theme.Success : Theme.TextSecondary;
                proxyListPanel.Children.Clear();
                foreach (var px in env.Items)
                {
                    var r = new DockPanel { Margin = new Thickness(0, 5, 0, 5) };
                    var btns = new StackPanel { Orientation = Orientation.Horizontal };
                    var useBtn = Theme.MakeButton(px.Active ? "✓ 当前使用中" : "启用此代理", px.Active ? "active-pill" : "primary", new Thickness(10, 4, 10, 4));
                    var probeBtn = Theme.MakeButton("⚡ 测速", padding: new Thickness(9, 4, 9, 4));
                    probeBtn.Margin = new Thickness(6, 0, 6, 0);
                    var delPxBtn = Theme.MakeButton("删除", "danger", new Thickness(9, 4, 9, 4));
                    var captured = px;
                    useBtn.Click += async (_, _) =>
                    {
                        try
                        {
                            if (captured.Active) await _client.DisconnectLocalProxyItemAsync(captured.Id);
                            else await _client.ConnectLocalProxyAsync(captured.Id);
                            await ReloadProxiesAsync();
                        }
                        catch (Exception ex) { MessageBox.Show(this, ex.Message, "切换代理失败"); }
                    };
                    probeBtn.Click += async (_, _) =>
                    {
                        probeBtn.IsEnabled = false;
                        probeBtn.Content = "测速中…";
                        try
                        {
                            var probe = await _client.ProbeLocalProxyAsync(captured.Id);
                            await ReloadProxiesAsync();
                            if (!probe.Ok)
                                MessageBox.Show(this, $"代理连接 Telegram 测速失败：{probe.Error}", "测速结果", MessageBoxButton.OK, MessageBoxImage.Warning);
                        }
                        catch (Exception ex) { MessageBox.Show(this, ex.Message, "测速失败"); }
                        finally { probeBtn.IsEnabled = true; probeBtn.Content = "⚡ 测速"; }
                    };
                    delPxBtn.Click += async (_, _) =>
                    {
                        try { await _client.DeleteLocalProxyAsync(captured.Id); await ReloadProxiesAsync(); }
                        catch (Exception ex) { MessageBox.Show(this, ex.Message, "删除代理失败"); }
                    };
                    btns.Children.Add(useBtn); btns.Children.Add(probeBtn); btns.Children.Add(delPxBtn);
                    DockPanel.SetDock(btns, Dock.Right);
                    r.Children.Add(btns);

                    var probeDesc = px.Probe == null
                        ? ""
                        : (px.Probe.Ok ? $"  ·  延迟 {px.Probe.LatencyMs} ms" : $"  ·  测速失败({px.Probe.Error})");
                    var labelText = string.IsNullOrWhiteSpace(px.Label) ? "代理" : px.Label;
                    r.Children.Add(Theme.MakeLabel($"🌐 {labelText}   {px.Address}   [{px.State}{probeDesc}]", 13, px.Active ? Theme.Success : Theme.TextPrimary, bold: px.Active));
                    proxyListPanel.Children.Add(r);
                }
            }
            catch { }
        }
        addProxyBtn.Click += async (_, _) =>
        {
            var rawUrl = proxyUrlBox.Text.Trim();
            if (string.IsNullOrWhiteSpace(rawUrl))
            {
                MessageBox.Show(this, "请输入代理地址（例如 socks5://192.168.1.100:7890）。", "提示");
                return;
            }
            addProxyBtn.IsEnabled = false;
            try
            {
                var created = await _client.AddLocalProxyAsync(proxyNameBox.Text.Trim(), rawUrl);
                proxyUrlBox.Text = "";
                if (!string.IsNullOrEmpty(created.Id))
                {
                    try { await _client.ConnectLocalProxyAsync(created.Id); } catch { }
                }
                await ReloadProxiesAsync();
            }
            catch (Exception ex) { MessageBox.Show(this, ex.Message, "添加代理失败"); }
            finally { addProxyBtn.IsEnabled = true; }
        };
        directBtn.Click += async (_, _) =>
        {
            try { await _client.DisconnectLocalProxyToDirectAsync(); await ReloadProxiesAsync(); }
            catch (Exception ex) { MessageBox.Show(this, ex.Message, "切换直连失败"); }
        };
        _ = ReloadProxiesAsync();

        // 4. Local Telegram Account Login Card (Zero-Config Built-In API + Optional Custom Override)
        var accStack = new StackPanel();
        var accHead = new DockPanel();
        var accStatusBadge = Theme.MakeLabel("○ 未登录（内置客户端凭据已就绪）", 12.5, Theme.TextSecondary, bold: true);
        accStatusBadge.HorizontalAlignment = HorizontalAlignment.Right;
        DockPanel.SetDock(accStatusBadge, Dock.Right);
        accHead.Children.Add(accStatusBadge);
        accHead.Children.Add(Theme.MakeLabel("本机 Telegram 账号登录（免申请凭据 · 一键扫码或手机号登录）", 15, Theme.TextPrimary, bold: true));
        accStack.Children.Add(accHead);

        var idBox = Theme.MakeTextBox("默认 primary", 120); idBox.Text = _localAccountId ?? "primary";
        var labelBox = Theme.MakeTextBox("默认 主账号", 120); labelBox.Text = "主账号";
        var apiIdBox = Theme.MakeTextBox("留空自动使用内置凭据", 160);
        var apiHashBox = Theme.MakePasswordBox(240);

        string ActiveAccId() => string.IsNullOrWhiteSpace(idBox.Text) ? (_localAccountId ?? "primary") : idBox.Text.Trim();

        // Primary 1-Click QR Login Bar
        var quickQrRow = new WrapPanel { Margin = new Thickness(0, 12, 0, 6) };
        var oneClickQrBtn = Theme.MakeButton("📱 一键生成二维码扫码登录（推荐）", "primary", new Thickness(16, 8, 16, 8));
        oneClickQrBtn.Margin = new Thickness(0, 0, 10, 6);
        var refreshQrBtn = Theme.MakeButton("🔄 刷新二维码", padding: new Thickness(12, 8, 12, 8));
        refreshQrBtn.Margin = new Thickness(0, 0, 10, 6);
        var logoutAccBtn = Theme.MakeButton("退出当前账号", "danger", new Thickness(12, 8, 12, 8));
        logoutAccBtn.Margin = new Thickness(0, 0, 10, 6);
        logoutAccBtn.Visibility = Visibility.Collapsed;

        quickQrRow.Children.Add(oneClickQrBtn);
        quickQrRow.Children.Add(refreshQrBtn);
        quickQrRow.Children.Add(logoutAccBtn);
        accStack.Children.Add(quickQrRow);

        _qrHintLabel = Theme.MakeLabel("无需去网站申请 API ID / Hash！直接点击上方「📱 一键生成二维码扫码登录」，或在下方输入手机号验证码即可登录。", 12.5, Theme.TextSecondary);
        accStack.Children.Add(_qrHintLabel);

        _qrImageControl = new Image { Width = 216, Height = 216, Stretch = Stretch.Uniform };
        RenderOptions.SetBitmapScalingMode(_qrImageControl, BitmapScalingMode.NearestNeighbor);
        var qrFrame = new Border
        {
            Background = Brushes.White,
            CornerRadius = new CornerRadius(10),
            Padding = new Thickness(10),
            Margin = new Thickness(0, 10, 0, 10),
            HorizontalAlignment = HorizontalAlignment.Left,
            Visibility = Visibility.Collapsed,
            Child = _qrImageControl
        };
        accStack.Children.Add(qrFrame);

        // Phone + Code + 2FA fallback row (works out-of-the-box with built-in credentials too)
        var phoneWrap = new WrapPanel { Margin = new Thickness(0, 8, 0, 4) };
        var phoneBox = Theme.MakeTextBox("例如 +8613800000000", 165);
        var sendCodeBtn = Theme.MakeButton("发送验证码");
        sendCodeBtn.VerticalAlignment = VerticalAlignment.Bottom;
        sendCodeBtn.Margin = new Thickness(0, 0, 16, 8);

        var smsBox = Theme.MakeTextBox("收到的验证码", 115);
        var subCodeBtn = Theme.MakeButton("提交验证码");
        subCodeBtn.VerticalAlignment = VerticalAlignment.Bottom;
        subCodeBtn.Margin = new Thickness(0, 0, 16, 8);

        var pwd2faBox = Theme.MakePasswordBox(150);
        var sub2faBtn = Theme.MakeButton("提交两步验证密码", "primary");
        sub2faBtn.VerticalAlignment = VerticalAlignment.Bottom;
        sub2faBtn.Margin = new Thickness(0, 0, 0, 8);

        phoneWrap.Children.Add(Theme.LabeledField("国际格式手机号 (+国家码)", phoneBox));
        phoneWrap.Children.Add(sendCodeBtn);
        phoneWrap.Children.Add(Theme.LabeledField("Telegram 验证码", smsBox));
        phoneWrap.Children.Add(subCodeBtn);
        phoneWrap.Children.Add(Theme.LabeledField("两步验证密码 (2FA，如已开启)", pwd2faBox));
        phoneWrap.Children.Add(sub2faBtn);
        accStack.Children.Add(phoneWrap);

        // Collapsible Optional Custom API Credentials / Multi-Account Section
        var toggleAdvBtn = Theme.MakeButton("▸ 高级选项：自定义 API ID / API Hash 或多账号标识（可选，默认无需填写）", "ghost", new Thickness(8, 5, 8, 5));
        toggleAdvBtn.HorizontalAlignment = HorizontalAlignment.Left;
        toggleAdvBtn.Margin = new Thickness(0, 6, 0, 0);
        accStack.Children.Add(toggleAdvBtn);

        var advPanel = new Border
        {
            Background = Theme.BgInput,
            BorderBrush = Theme.BorderSubtle,
            BorderThickness = new Thickness(1),
            CornerRadius = new CornerRadius(8),
            Padding = new Thickness(12, 10, 12, 6),
            Margin = new Thickness(0, 6, 0, 0),
            Visibility = Visibility.Collapsed
        };
        var advStack = new StackPanel();
        advStack.Children.Add(Theme.MakeLabel("仅在您希望使用自己在 my.telegram.org 申请的专属 API 凭据、或切换多账号标识时填写；留空保存将恢复使用内置默认凭据。", 12, Theme.TextMuted));
        var formWrap = new WrapPanel { Margin = new Thickness(0, 8, 0, 0) };
        var saveAccBtn = Theme.MakeButton("保存高级设置并扫码", "primary");
        saveAccBtn.VerticalAlignment = VerticalAlignment.Bottom;
        saveAccBtn.Margin = new Thickness(0, 0, 8, 8);

        formWrap.Children.Add(Theme.LabeledField("账号标识", idBox));
        formWrap.Children.Add(Theme.LabeledField("显示名称", labelBox));
        formWrap.Children.Add(Theme.LabeledField("自定义 API ID (可选)", apiIdBox));
        formWrap.Children.Add(Theme.LabeledField("自定义 API Hash (可选)", apiHashBox));
        formWrap.Children.Add(saveAccBtn);
        advStack.Children.Add(formWrap);
        advPanel.Child = advStack;
        accStack.Children.Add(advPanel);

        toggleAdvBtn.Click += (_, _) =>
        {
            bool open = advPanel.Visibility != Visibility.Visible;
            advPanel.Visibility = open ? Visibility.Visible : Visibility.Collapsed;
            toggleAdvBtn.Content = (open ? "▾ " : "▸ ") + "高级选项：自定义 API ID / API Hash 或多账号标识（可选，默认无需填写）";
        };

        async Task RefreshAccountCardStateAsync()
        {
            try
            {
                var st = await _client.GetLocalAccountStatusAsync(ActiveAccId());
                if (st.Status == "authorized")
                {
                    var who = string.IsNullOrWhiteSpace(st.DisplayName) ? st.AccountId : st.DisplayName;
                    if (!string.IsNullOrWhiteSpace(st.Username)) who += $" (@{st.Username})";
                    accStatusBadge.Text = $"● 已登录：{who}";
                    accStatusBadge.Foreground = Theme.Success;
                    logoutAccBtn.Visibility = Visibility.Visible;
                }
                else
                {
                    accStatusBadge.Text = "○ 未登录（内置客户端凭据已就绪）";
                    accStatusBadge.Foreground = Theme.TextSecondary;
                    logoutAccBtn.Visibility = Visibility.Collapsed;
                }
            }
            catch { }
        }
        _ = RefreshAccountCardStateAsync();

        async Task StartQrFlowAsync(string accId)
        {
            _qrWatchCts?.Cancel();
            _qrWatchCts = new CancellationTokenSource();
            var ct = _qrWatchCts.Token;

            _localAccountId = accId;
            qrFrame.Visibility = Visibility.Collapsed;
            if (_qrHintLabel != null)
            {
                _qrHintLabel.Text = "正在连接 Telegram 生成登录二维码（如使用代理可能需要 1–5 秒）…";
                _qrHintLabel.Foreground = Theme.AccentHover;
            }
            try
            {
                await _client.StartLocalQrAsync(accId);
            }
            catch (Exception ex)
            {
                if (_qrHintLabel != null)
                {
                    _qrHintLabel.Text = $"连接 Telegram 失败：{ex.Message}（请检查上方代理是否已启用并可测速连通）";
                    _qrHintLabel.Foreground = Theme.Danger;
                }
                throw;
            }

            // Poll until qr_url is ready or already authorized / error
            string lastQrUrl = "";
            for (int attempt = 0; attempt < 28 && !ct.IsCancellationRequested; attempt++)
            {
                await Task.Delay(500, ct);
                var st = await _client.GetLocalAccountStatusAsync(accId);
                if (st.Status == "authorized")
                {
                    qrFrame.Visibility = Visibility.Collapsed;
                    if (_qrHintLabel != null) { _qrHintLabel.Text = $"✓ 已登录成功：{st.DisplayName}"; _qrHintLabel.Foreground = Theme.Success; }
                    await RefreshAccountCardStateAsync();
                    await BootstrapCurrentNodeAsync();
                    return;
                }
                if (!string.IsNullOrEmpty(st.Error) && string.IsNullOrEmpty(st.QrUrl))
                {
                    if (_qrHintLabel != null) { _qrHintLabel.Text = $"连接 Telegram 失败：{st.Error}（请检查上方代理是否启用并可连通）"; _qrHintLabel.Foreground = Theme.Danger; }
                    return;
                }
                if (!string.IsNullOrEmpty(st.QrUrl))
                {
                    lastQrUrl = st.QrUrl;
                    break;
                }
            }

            if (string.IsNullOrEmpty(lastQrUrl))
            {
                if (_qrHintLabel != null) { _qrHintLabel.Text = "二维码生成超时，请先点击上方代理右侧「⚡ 测速」确认代理可连通 Telegram，再点击「刷新二维码」。"; _qrHintLabel.Foreground = Theme.Warning; }
                return;
            }

            async Task RenderQrPngAsync()
            {
                var png = await _client.GetLocalQrPngAsync(accId);
                using var ms = new MemoryStream(png);
                var bmp = new BitmapImage();
                bmp.BeginInit(); bmp.CacheOption = BitmapCacheOption.OnLoad; bmp.StreamSource = ms; bmp.EndInit(); bmp.Freeze();
                if (_qrImageControl != null) _qrImageControl.Source = bmp;
                qrFrame.Visibility = Visibility.Visible;
                if (_qrHintLabel != null)
                {
                    _qrHintLabel.Text = "请打开手机 Telegram → 设置 (Settings) → 设备 (Devices) → 扫描二维码（扫码后会自动登录并同步会话）。";
                    _qrHintLabel.Foreground = Theme.AccentHover;
                }
            }
            await RenderQrPngAsync();

            // Background watcher: auto-refresh rotated QR tokens & detect scan / 2FA / authorized!
            _ = Task.Run(async () =>
            {
                while (!ct.IsCancellationRequested)
                {
                    try
                    {
                        await Task.Delay(1500, ct);
                        var st = await _client.GetLocalAccountStatusAsync(accId);
                        if (st.Status == "authorized")
                        {
                            try { await _client.SyncChatsAsync(accId); } catch { }
                            await Dispatcher.InvokeAsync(async () =>
                            {
                                qrFrame.Visibility = Visibility.Collapsed;
                                if (_qrHintLabel != null) { _qrHintLabel.Text = $"✓ 登录成功（{st.DisplayName}），已自动同步会话列表！"; _qrHintLabel.Foreground = Theme.Success; }
                                await RefreshAccountCardStateAsync();
                                await BootstrapCurrentNodeAsync();
                            });
                            break;
                        }
                        if (st.Status is "password_required" or "awaiting_password")
                        {
                            await Dispatcher.InvokeAsync(() =>
                            {
                                qrFrame.Visibility = Visibility.Collapsed;
                                if (_qrHintLabel != null)
                                {
                                    _qrHintLabel.Text = "🔐 扫码成功！该账号开启了两步验证 (2FA)，请在下方输入「两步验证密码」并点击提交。";
                                    _qrHintLabel.Foreground = Theme.Warning;
                                }
                                pwd2faBox.Focus();
                            });
                            break;
                        }
                        if (!string.IsNullOrEmpty(st.QrUrl) && st.QrUrl != lastQrUrl)
                        {
                            lastQrUrl = st.QrUrl;
                            await Dispatcher.InvokeAsync(RenderQrPngAsync);
                        }
                    }
                    catch { break; }
                }
            }, ct);
        }

        oneClickQrBtn.Click += async (_, _) =>
        {
            oneClickQrBtn.IsEnabled = false;
            try { await StartQrFlowAsync(ActiveAccId()); }
            catch (Exception ex) { MessageBox.Show(this, ex.Message, "启动扫码失败"); }
            finally { oneClickQrBtn.IsEnabled = true; }
        };
        refreshQrBtn.Click += async (_, _) =>
        {
            refreshQrBtn.IsEnabled = false;
            try { await StartQrFlowAsync(ActiveAccId()); }
            catch (Exception ex) { MessageBox.Show(this, ex.Message, "刷新二维码失败"); }
            finally { refreshQrBtn.IsEnabled = true; }
        };
        logoutAccBtn.Click += async (_, _) =>
        {
            var id = ActiveAccId();
            if (MessageBox.Show(this, $"确定退出本机账号 [{id}] 的登录会话吗？", "退出登录", MessageBoxButton.YesNo, MessageBoxImage.Question) != MessageBoxResult.Yes)
                return;
            try
            {
                _qrWatchCts?.Cancel();
                await _client.LogoutLocalAccountAsync(id);
                qrFrame.Visibility = Visibility.Collapsed;
                if (_qrHintLabel != null) { _qrHintLabel.Text = "已退出登录。可随时重新扫码或使用手机号登录。"; _qrHintLabel.Foreground = Theme.TextSecondary; }
                await RefreshAccountCardStateAsync();
                await BootstrapCurrentNodeAsync();
            }
            catch (Exception ex) { MessageBox.Show(this, ex.Message, "退出失败"); }
        };
        saveAccBtn.Click += async (_, _) =>
        {
            var rawApiId = apiIdBox.Text.Trim();
            var rawApiHash = apiHashBox.Password.Trim();
            int aid = 0;
            if (!string.IsNullOrEmpty(rawApiId) || !string.IsNullOrEmpty(rawApiHash))
            {
                if (!int.TryParse(rawApiId, out aid) || aid <= 0 || string.IsNullOrEmpty(rawApiHash))
                {
                    MessageBox.Show(this, "如需使用自定义 API 凭据，请同时填写有效的数字 API ID 与 API Hash；两个都留空则自动使用内置默认凭据。", "提示");
                    return;
                }
            }
            try
            {
                var id = ActiveAccId();
                var lbl = string.IsNullOrWhiteSpace(labelBox.Text) ? (id == "primary" ? "主账号" : id) : labelBox.Text.Trim();
                await _client.SaveLocalAccountAsync(id, lbl, aid, rawApiHash);
                await StartQrFlowAsync(id);
            }
            catch (Exception ex) { MessageBox.Show(this, ex.Message, "保存设置失败"); }
        };
        sendCodeBtn.Click += async (_, _) =>
        {
            var phone = phoneBox.Text.Trim();
            if (string.IsNullOrEmpty(phone))
            {
                MessageBox.Show(this, "请输入带国际区号的手机号（例如 +8613800000000）。", "提示");
                return;
            }
            sendCodeBtn.IsEnabled = false;
            try
            {
                var id = ActiveAccId();
                _localAccountId = id;
                if (_qrHintLabel != null) { _qrHintLabel.Text = "正在连接 Telegram 请求发送登录验证码…"; _qrHintLabel.Foreground = Theme.AccentHover; }
                await _client.StartLocalPhoneAsync(id, phone);
                qrFrame.Visibility = Visibility.Collapsed;
                if (_qrHintLabel != null) { _qrHintLabel.Text = "✓ 验证码已发送至您的手机 Telegram 客户端（或短信），请在下方输入验证码并提交。"; _qrHintLabel.Foreground = Theme.Success; }
                smsBox.Focus();
            }
            catch (Exception ex)
            {
                if (_qrHintLabel != null) { _qrHintLabel.Text = $"发送验证码失败：{ex.Message}"; _qrHintLabel.Foreground = Theme.Danger; }
                MessageBox.Show(this, ex.Message, "发送验证码失败");
            }
            finally { sendCodeBtn.IsEnabled = true; }
        };
        subCodeBtn.Click += async (_, _) =>
        {
            var code = smsBox.Text.Trim();
            if (string.IsNullOrEmpty(code))
            {
                MessageBox.Show(this, "请输入收到的 Telegram 验证码。", "提示");
                return;
            }
            subCodeBtn.IsEnabled = false;
            try
            {
                var id = ActiveAccId();
                var st = await _client.SubmitLocalCodeAsync(id, code);
                smsBox.Text = "";
                if (st.Status == "authorized")
                {
                    try { await _client.SyncChatsAsync(id); } catch { }
                    if (_qrHintLabel != null) { _qrHintLabel.Text = $"✓ 登录成功（{st.DisplayName}），已自动同步会话列表！"; _qrHintLabel.Foreground = Theme.Success; }
                    await RefreshAccountCardStateAsync();
                    await BootstrapCurrentNodeAsync();
                }
                else if (st.Status is "password_required" or "awaiting_password")
                {
                    if (_qrHintLabel != null) { _qrHintLabel.Text = "🔐 验证码通过！该账号开启了两步验证 (2FA)，请在右侧输入两步验证密码并点击提交。"; _qrHintLabel.Foreground = Theme.Warning; }
                    pwd2faBox.Focus();
                }
                else
                {
                    if (_qrHintLabel != null) { _qrHintLabel.Text = $"当前登录状态：{st.Status}"; _qrHintLabel.Foreground = Theme.AccentHover; }
                    await BootstrapCurrentNodeAsync();
                }
            }
            catch (Exception ex) { MessageBox.Show(this, ex.Message, "验证码校验失败"); }
            finally { subCodeBtn.IsEnabled = true; }
        };
        sub2faBtn.Click += async (_, _) =>
        {
            if (string.IsNullOrEmpty(pwd2faBox.Password))
            {
                MessageBox.Show(this, "请输入您的 Telegram 两步验证密码。", "提示");
                return;
            }
            sub2faBtn.IsEnabled = false;
            try
            {
                var id = ActiveAccId();
                var st = await _client.SubmitLocalPasswordAsync(id, pwd2faBox.Password);
                pwd2faBox.Password = "";
                try { await _client.SyncChatsAsync(id); } catch { }
                if (_qrHintLabel != null) { _qrHintLabel.Text = $"✓ 登录成功（{st.DisplayName}），已自动同步会话列表！"; _qrHintLabel.Foreground = Theme.Success; }
                await RefreshAccountCardStateAsync();
                await BootstrapCurrentNodeAsync();
                MessageBox.Show(this, "Telegram 账号登录成功！", "成功");
            }
            catch (Exception ex) { MessageBox.Show(this, ex.Message, "两步验证失败"); }
            finally { sub2faBtn.IsEnabled = true; }
        };

        stack.Children.Add(Theme.MakeCard(accStack));
        return new ScrollViewer { VerticalScrollBarVisibility = ScrollBarVisibility.Auto, Content = stack };
    }

    // ═══════════════════ ACTIONS & OS NATIVE HELPERS ═══════════════════
    private async Task OpenPairRemoteDialogAsync()
    {
        var dlg = new PairRemoteNodeDialog(this);
        if (dlg.ShowDialog() == true && dlg.CreatedNode != null)
        {
            _settings.RemoteNodes.Add(dlg.CreatedNode);
            _settings.Save();
            await SwitchActiveNodeAsync(dlg.CreatedNode);
        }
    }

    private async Task ChooseDefaultDirectoryAsync()
    {
        if (_client.Profile.IsLocal)
        {
            var dlg = new OpenFolderDialog
            {
                Title = "选择默认下载保存目录（支持任意盘符 C:\\ / D:\\ / E:\\ 与任意文件夹）",
                Multiselect = false
            };
            if (Directory.Exists(_currentLocalSaveDir)) dlg.InitialDirectory = _currentLocalSaveDir;
            if (dlg.ShowDialog(this) == true && !string.IsNullOrWhiteSpace(dlg.FolderName))
            {
                try
                {
                    await _client.SelectArbitraryLocalFolderAsync(dlg.FolderName);
                    _currentLocalSaveDir = dlg.FolderName;
                    _settings.LocalDefaultDownloadDir = dlg.FolderName;
                    _settings.Save();
                    await RefreshSnapshotAndDownloadsAsync();
                }
                catch (Exception ex)
                {
                    MessageBox.Show(this, ex.Message, "切换本地目录失败", MessageBoxButton.OK, MessageBoxImage.Warning);
                }
            }
        }
        else
        {
            var picker = new RemoteDirectoryPickerDialog(this, _client, _currentRemoteSubDir);
            if (picker.ShowDialog() == true)
            {
                try
                {
                    await _client.SelectRemoteSubdirectoryAsync(picker.SelectedPath);
                    await RefreshSnapshotAndDownloadsAsync();
                }
                catch (Exception ex)
                {
                    MessageBox.Show(this, ex.Message, "切换远程目录失败", MessageBoxButton.OK, MessageBoxImage.Warning);
                }
            }
        }
    }

    private async Task OpenNewDownloadModalAsync(long chatId, List<MediaItem> items)
    {
        string initFolder = _client.Profile.IsLocal ? _currentLocalSaveDir : _currentRemoteSubDir;
        var dlg = new NewDownloadDialog(this, _client, items, initFolder);
        if (dlg.ShowDialog() == true && dlg.Confirmed)
        {
            try
            {
                int created = await _client.EnqueueDownloadsAsync(
                    _localAccountId,
                    chatId,
                    items,
                    _client.Profile.IsLocal ? dlg.ChosenFolder : null,
                    _client.Profile.IsLocal ? null : dlg.ChosenFolder,
                    dlg.SaveAsDefault,
                    dlg.CustomFileName,
                    dlg.FlatDirectory,
                    dlg.StartPaused,
                    dlg.Prioritize);
                if (_client.Profile.IsLocal && dlg.SaveAsDefault)
                {
                    _currentLocalSaveDir = dlg.ChosenFolder;
                    _settings.LocalDefaultDownloadDir = dlg.ChosenFolder;
                    _settings.Save();
                }
                foreach (var it in items)
                {
                    _checkedMediaMap.Remove(it.UniqueKey);
                    _convCheckedMedia.Remove(it.UniqueKey);
                }
                await RefreshSnapshotAndDownloadsAsync();
                SwitchTab("queue");
            }
            catch (Exception ex)
            {
                MessageBox.Show(this, ex.Message, "创建下载任务失败", MessageBoxButton.OK, MessageBoxImage.Warning);
            }
        }
    }

    private async Task ExecuteSingleTaskActionAsync(string taskId, string action)
    {
        try
        {
            await _client.SingleTaskActionAsync(taskId, action);
            await RefreshSnapshotAndDownloadsAsync();
            RenderTaskRows();
        }
        catch (Exception ex) { MessageBox.Show(this, ex.Message, "操作失败"); }
    }

    private async Task ExecuteBatchTaskActionAsync(IEnumerable<string> ids, string action)
    {
        var list = ids.ToList();
        if (list.Count == 0) return;
        try
        {
            await _client.BatchDownloadActionAsync(list, action);
            await RefreshSnapshotAndDownloadsAsync();
            RenderTaskRows();
        }
        catch (Exception ex) { MessageBox.Show(this, ex.Message, "批量操作失败"); }
    }

    private async Task PromptAndDeleteTasksAsync(List<string> ids)
    {
        if (ids.Count == 0) return;
        var dlg = new DeleteTasksDialog(this, ids.Count, _client.Profile.DisplayLabel);
        if (dlg.ShowDialog() == true)
        {
            await DeleteTasksDirectAsync(ids, dlg.DeleteLocalFiles);
        }
    }

    private async Task DeleteTasksDirectAsync(List<string> ids, bool deleteFiles)
    {
        try
        {
            await _client.BatchDownloadActionAsync(ids, "delete", deleteFiles);
            foreach (var id in ids) _selectedTaskIds.Remove(id);
            await RefreshSnapshotAndDownloadsAsync();
            RenderTaskRows();
        }
        catch (Exception ex) { MessageBox.Show(this, ex.Message, "删除任务失败"); }
    }

    private static void OpenFileWithShell(string fullPath)
    {
        try
        {
            if (File.Exists(fullPath))
                Process.Start(new ProcessStartInfo(fullPath) { UseShellExecute = true });
        }
        catch { }
    }

    private static void RevealFileInExplorer(string fullPath)
    {
        try
        {
            if (File.Exists(fullPath))
                Process.Start(new ProcessStartInfo("explorer.exe", $"/select,\"{fullPath}\"") { UseShellExecute = true });
            else if (Directory.Exists(Path.GetDirectoryName(fullPath)))
                OpenFolderInExplorer(Path.GetDirectoryName(fullPath)!);
        }
        catch { }
    }

    private static void OpenFolderInExplorer(string folderPath)
    {
        try
        {
            if (!string.IsNullOrWhiteSpace(folderPath))
            {
                Directory.CreateDirectory(folderPath);
                Process.Start(new ProcessStartInfo("explorer.exe", $"\"{folderPath}\"") { UseShellExecute = true });
            }
        }
        catch { }
    }
}
