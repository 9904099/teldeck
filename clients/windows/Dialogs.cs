using System.Windows;
using System.Windows.Controls;
using Microsoft.Win32;

namespace Teldeck.Desktop;

public sealed class PairRemoteNodeDialog : Window
{
    public NodeProfile? CreatedNode { get; private set; }
    private readonly TextBox _urlBox;
    private readonly TextBox _codeBox;
    private readonly TextBox _nameBox;
    private readonly CheckBox _trustTlsBox;
    private readonly TextBlock _errorText;
    private readonly Button _submitBtn;

    public PairRemoteNodeDialog(Window owner)
    {
        Owner = owner;
        Title = "关联远程节点（飞牛 NAS / Windows 电脑）";
        Width = 520;
        Height = 430;
        WindowStartupLocation = WindowStartupLocation.CenterOwner;
        ResizeMode = ResizeMode.NoResize;
        Background = Theme.BgWindow;
        FontFamily = Theme.UiFont;
        Theme.ApplyDarkTitleBar(this);

        var root = new StackPanel { Margin = new Thickness(22) };
        root.Children.Add(Theme.MakeLabel("关联远程 Teldeck 节点", 18, Theme.TextPrimary, bold: true));
        root.Children.Add(new TextBlock
        {
            Text = "在飞牛 fnOS 或另一台 Windows 的 Teldeck「远程互联 → 生成配对码」获取一次性配对码。关联后可在顶部随时切换操作本机或远程节点。",
            Foreground = Theme.TextSecondary,
            TextWrapping = TextWrapping.Wrap,
            FontSize = 12.5,
            Margin = new Thickness(0, 6, 0, 16)
        });

        root.Children.Add(Theme.MakeLabel("远程节点地址（支持 HTTPS 域名或局域网/组网 IP:端口）", 12.5, Theme.TextSecondary));
        _urlBox = Theme.MakeTextBox("例如 https://teldeck.example.com 或 http://192.168.1.100:18788");
        _urlBox.Margin = new Thickness(0, 5, 0, 12);
        root.Children.Add(_urlBox);

        root.Children.Add(Theme.MakeLabel("5 分钟一次性配对码", 12.5, Theme.TextSecondary));
        _codeBox = Theme.MakeTextBox("输入 16 位配对码");
        _codeBox.Margin = new Thickness(0, 5, 0, 12);
        root.Children.Add(_codeBox);

        root.Children.Add(Theme.MakeLabel("本机显示名称", 12.5, Theme.TextSecondary));
        _nameBox = Theme.MakeTextBox();
        _nameBox.Text = $"Windows ({Environment.MachineName})";
        _nameBox.Margin = new Thickness(0, 5, 0, 12);
        root.Children.Add(_nameBox);

        _trustTlsBox = new CheckBox
        {
            Content = "信任局域网自签名 HTTPS 证书（飞牛内网直连推荐勾选）",
            Foreground = Theme.TextSecondary,
            IsChecked = true,
            Margin = new Thickness(0, 2, 0, 10)
        };
        root.Children.Add(_trustTlsBox);

        _errorText = new TextBlock
        {
            Foreground = Theme.Danger,
            TextWrapping = TextWrapping.Wrap,
            FontSize = 12.5,
            Margin = new Thickness(0, 0, 0, 12)
        };
        root.Children.Add(_errorText);

        var foot = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right };
        var cancelBtn = Theme.MakeButton("取消");
        cancelBtn.Margin = new Thickness(0, 0, 10, 0);
        cancelBtn.Click += (_, _) => DialogResult = false;

        _submitBtn = Theme.MakeButton("立即关联并连接", "primary");
        _submitBtn.Click += async (_, _) => await ClaimAsync();

        foot.Children.Add(cancelBtn);
        foot.Children.Add(_submitBtn);
        root.Children.Add(foot);
        Content = root;
    }

    private async Task ClaimAsync()
    {
        _errorText.Text = "";
        var url = _urlBox.Text.Trim();
        var code = _codeBox.Text.Trim();
        var name = _nameBox.Text.Trim();
        if (string.IsNullOrEmpty(url) || string.IsNullOrEmpty(code))
        {
            _errorText.Text = "请填写远程节点地址和一次性配对码。";
            return;
        }
        if (string.IsNullOrEmpty(name)) name = Environment.MachineName;

        _submitBtn.IsEnabled = false;
        _submitBtn.Content = "正在验证配对…";
        try
        {
            var claimed = await TeldeckApiClient.ClaimRemoteNodeAsync(url, code, name, _trustTlsBox.IsChecked == true);
            CreatedNode = new NodeProfile
            {
                Id = Guid.NewGuid().ToString("N"),
                Name = string.IsNullOrWhiteSpace(claimed.NodeName) ? new Uri(TeldeckApiClient.NormalizeBaseUrl(url)).Host : claimed.NodeName,
                BaseUrl = TeldeckApiClient.NormalizeBaseUrl(url).TrimEnd('/'),
                BearerToken = claimed.Token,
                AccountId = claimed.AccountId,
                Platform = claimed.Platform,
                TrustSelfSigned = _trustTlsBox.IsChecked == true
            };
            DialogResult = true;
        }
        catch (Exception ex)
        {
            _errorText.Text = ex.Message;
        }
        finally
        {
            _submitBtn.IsEnabled = true;
            _submitBtn.Content = "立即关联并连接";
        }
    }
}

public sealed class RemoteDirectoryPickerDialog : Window
{
    private readonly TeldeckApiClient _client;
    private readonly TextBlock _pathLabel;
    private readonly ListBox _dirList;
    private readonly TextBox _newDirBox;
    private string _currentPath;
    public string SelectedPath { get; private set; }

    public RemoteDirectoryPickerDialog(Window owner, TeldeckApiClient client, string initialPath)
    {
        Owner = owner;
        _client = client;
        _currentPath = initialPath ?? "";
        SelectedPath = _currentPath;

        Title = $"选择远程保存目录 · {client.Profile.Name}";
        Width = 560;
        Height = 480;
        WindowStartupLocation = WindowStartupLocation.CenterOwner;
        Background = Theme.BgWindow;
        FontFamily = Theme.UiFont;
        Theme.ApplyDarkTitleBar(this);

        var grid = new Grid { Margin = new Thickness(18) };
        grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        grid.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });

        var topBar = new DockPanel { Margin = new Thickness(0, 0, 0, 10) };
        var upBtn = Theme.MakeButton("↑ 上一级");
        upBtn.Margin = new Thickness(0, 0, 10, 0);
        upBtn.Click += async (_, _) =>
        {
            if (string.IsNullOrEmpty(_currentPath)) return;
            var idx = _currentPath.LastIndexOf('/');
            await LoadPathAsync(idx < 0 ? "" : _currentPath[..idx]);
        };
        var rootBtn = Theme.MakeButton("根目录");
        rootBtn.Margin = new Thickness(0, 0, 10, 0);
        rootBtn.Click += async (_, _) => await LoadPathAsync("");
        _pathLabel = Theme.MakeLabel("当前子目录：/（默认下载根）", 13, Theme.AccentHover, bold: true);
        DockPanel.SetDock(upBtn, Dock.Left);
        DockPanel.SetDock(rootBtn, Dock.Left);
        topBar.Children.Add(upBtn);
        topBar.Children.Add(rootBtn);
        topBar.Children.Add(_pathLabel);
        Grid.SetRow(topBar, 0);
        grid.Children.Add(topBar);

        _dirList = new ListBox
        {
            Background = Theme.BgCard,
            Foreground = Theme.TextPrimary,
            BorderBrush = Theme.BorderSubtle,
            BorderThickness = new Thickness(1),
            FontSize = 13.5
        };
        _dirList.MouseDoubleClick += async (_, _) =>
        {
            if (_dirList.SelectedItem is DirectoryEntryItem entry)
                await LoadPathAsync(entry.Path);
        };
        Grid.SetRow(_dirList, 1);
        grid.Children.Add(_dirList);

        var mkdirRow = new DockPanel { Margin = new Thickness(0, 10, 0, 14) };
        var createBtn = Theme.MakeButton("+ 新建子文件夹");
        createBtn.Margin = new Thickness(8, 0, 0, 0);
        DockPanel.SetDock(createBtn, Dock.Right);
        _newDirBox = Theme.MakeTextBox("在当前远程位置新建文件夹名称");
        createBtn.Click += async (_, _) =>
        {
            var name = _newDirBox.Text.Trim();
            if (string.IsNullOrEmpty(name)) return;
            var target = string.IsNullOrEmpty(_currentPath) ? name : $"{_currentPath}/{name}";
            try
            {
                await _client.CreateSubdirectoryAsync("", target);
                _newDirBox.Text = "";
                await LoadPathAsync(target);
            }
            catch (Exception ex)
            {
                MessageBox.Show(this, ex.Message, "新建远程目录失败", MessageBoxButton.OK, MessageBoxImage.Warning);
            }
        };
        mkdirRow.Children.Add(createBtn);
        mkdirRow.Children.Add(_newDirBox);
        Grid.SetRow(mkdirRow, 2);
        grid.Children.Add(mkdirRow);

        var foot = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right };
        var openSubBtn = Theme.MakeButton("进入选中子目录");
        openSubBtn.Margin = new Thickness(0, 0, 10, 0);
        openSubBtn.Click += async (_, _) =>
        {
            if (_dirList.SelectedItem is DirectoryEntryItem entry)
                await LoadPathAsync(entry.Path);
        };
        var cancelBtn = Theme.MakeButton("取消");
        cancelBtn.Margin = new Thickness(0, 0, 10, 0);
        cancelBtn.Click += (_, _) => DialogResult = false;
        var okBtn = Theme.MakeButton("使用当前目录", "primary");
        okBtn.Click += (_, _) =>
        {
            SelectedPath = _currentPath;
            DialogResult = true;
        };
        foot.Children.Add(openSubBtn);
        foot.Children.Add(cancelBtn);
        foot.Children.Add(okBtn);
        Grid.SetRow(foot, 3);
        grid.Children.Add(foot);

        Content = grid;
        Loaded += async (_, _) => await LoadPathAsync(_currentPath);
    }

    private async Task LoadPathAsync(string relPath)
    {
        try
        {
            var res = await _client.GetDirectoryChildrenAsync("", relPath);
            _currentPath = res.Path ?? "";
            _pathLabel.Text = string.IsNullOrEmpty(_currentPath) ? "当前位置：/（远程默认根目录）" : $"当前位置：/{_currentPath}";
            _dirList.Items.Clear();
            foreach (var item in res.Items)
            {
                _dirList.Items.Add(item);
            }
            _dirList.DisplayMemberPath = "Name";
        }
        catch (Exception ex)
        {
            MessageBox.Show(this, ex.Message, "读取远程目录失败", MessageBoxButton.OK, MessageBoxImage.Warning);
        }
    }
}

public sealed class NewDownloadDialog : Window
{
    public bool Confirmed { get; private set; }
    public string ChosenFolder { get; private set; } = "";
    public string CustomFileName { get; private set; } = "";
    public bool SaveAsDefault { get; private set; }
    public bool FlatDirectory { get; private set; }
    public bool StartPaused { get; private set; }
    public bool Prioritize { get; private set; }

    public NewDownloadDialog(
        Window owner,
        TeldeckApiClient client,
        List<MediaItem> items,
        string defaultFolder)
    {
        Owner = owner;
        ChosenFolder = defaultFolder;
        bool isLocal = client.Profile.IsLocal;
        long totalBytes = items.Sum(x => x.Size);

        Title = items.Count == 1
            ? $"新建下载任务 · {(isLocal ? "保存到本机" : $"下载到远程 [{client.Profile.Name}]")}"
            : $"批量新建下载任务 ({items.Count} 个文件) · {(isLocal ? "保存到本机" : $"下载到远程 [{client.Profile.Name}]")}";
        Width = 600;
        Height = items.Count == 1 ? 470 : 530;
        WindowStartupLocation = WindowStartupLocation.CenterOwner;
        ResizeMode = ResizeMode.NoResize;
        Background = Theme.BgWindow;
        FontFamily = Theme.UiFont;
        Theme.ApplyDarkTitleBar(this);

        var root = new StackPanel { Margin = new Thickness(22) };
        var head = new DockPanel { Margin = new Thickness(0, 0, 0, 14) };
        head.Children.Add(Theme.MakeLabel(
            $"⚡ {(items.Count == 1 ? "新建单个下载" : $"批量新建 {items.Count} 个下载")}  ·  共约 {Formatters.Bytes(totalBytes)}",
            16, Theme.TextPrimary, bold: true));
        head.Children.Add(new Border
        {
            HorizontalAlignment = HorizontalAlignment.Right,
            Child = Theme.MakePill(
                isLocal ? "💻 下载到 Windows 本机磁盘" : $"🌐 直接下载到 {client.Profile.Name}",
                isLocal ? Theme.AccentSoft : Theme.SuccessSoft,
                isLocal ? Theme.AccentHover : Theme.Success)
        });
        root.Children.Add(head);

        TextBox? fileNameBox = null;
        if (items.Count == 1)
        {
            root.Children.Add(Theme.MakeLabel("文件名（可自由重命名）", 12.5, Theme.TextSecondary));
            fileNameBox = Theme.MakeTextBox();
            fileNameBox.Text = items[0].DisplayName;
            fileNameBox.Margin = new Thickness(0, 5, 0, 14);
            root.Children.Add(fileNameBox);
        }
        else
        {
            var previewList = new ListBox
            {
                Height = 135,
                Background = Theme.BgCard,
                Foreground = Theme.TextPrimary,
                BorderBrush = Theme.BorderSubtle,
                Margin = new Thickness(0, 0, 0, 14)
            };
            foreach (var m in items.Take(80))
                previewList.Items.Add($"{m.DisplayName}   ({Formatters.Bytes(m.Size)})");
            if (items.Count > 80)
                previewList.Items.Add($"… 以及另外 {items.Count - 80} 个文件");
            root.Children.Add(previewList);
        }

        root.Children.Add(Theme.MakeLabel(
            isLocal ? "保存到本机文件夹（支持任意盘符 C:\\ / D:\\ / E:\\ / 桌面 / 网络映射盘）" : $"保存到远程节点 [{client.Profile.Name}] 的子目录",
            12.5, Theme.TextSecondary));

        var dirRow = new DockPanel { Margin = new Thickness(0, 5, 0, 12) };
        var browseBtn = Theme.MakeButton(isLocal ? "📁 浏览任意文件夹…" : "📁 选择/新建远程目录…");
        browseBtn.Margin = new Thickness(8, 0, 0, 0);
        DockPanel.SetDock(browseBtn, Dock.Right);
        var dirBox = Theme.MakeTextBox(isLocal ? "输入或选择任意 Windows 文件夹路径" : "留空表示远程默认根目录，或填写相对子目录");
        dirBox.Text = defaultFolder;
        dirBox.IsReadOnly = !isLocal;

        browseBtn.Click += (_, _) =>
        {
            if (isLocal)
            {
                var dlg = new OpenFolderDialog
                {
                    Title = "选择下载保存目录（支持任意盘符与任意文件夹）",
                    Multiselect = false
                };
                if (!string.IsNullOrWhiteSpace(dirBox.Text) && Directory.Exists(dirBox.Text))
                    dlg.InitialDirectory = dirBox.Text;
                if (dlg.ShowDialog(this) == true && !string.IsNullOrWhiteSpace(dlg.FolderName))
                {
                    dirBox.Text = dlg.FolderName;
                }
            }
            else
            {
                var picker = new RemoteDirectoryPickerDialog(this, client, dirBox.Text);
                if (picker.ShowDialog() == true)
                {
                    dirBox.Text = picker.SelectedPath;
                }
            }
        };
        dirRow.Children.Add(browseBtn);
        dirRow.Children.Add(dirBox);
        root.Children.Add(dirRow);

        var saveDefaultChk = new CheckBox { Content = "同时设为默认下载目录", Foreground = Theme.TextSecondary, Margin = new Thickness(0, 2, 0, 8) };
        var flatChk = new CheckBox { Content = "直接保存到所选文件夹（不按会话 ID 自动建子目录）", Foreground = Theme.TextSecondary, IsChecked = true, Margin = new Thickness(0, 0, 0, 8) };
        var startNowChk = new CheckBox { Content = "立即开始高速下载", Foreground = Theme.TextSecondary, IsChecked = true, Margin = new Thickness(0, 0, 0, 8) };
        var priorityChk = new CheckBox { Content = "优先插队下载（置顶）", Foreground = Theme.TextSecondary, Margin = new Thickness(0, 0, 0, 18) };

        root.Children.Add(saveDefaultChk);
        root.Children.Add(flatChk);
        root.Children.Add(startNowChk);
        root.Children.Add(priorityChk);

        var foot = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right };
        var cancelBtn = Theme.MakeButton("取消");
        cancelBtn.Margin = new Thickness(0, 0, 10, 0);
        cancelBtn.Click += (_, _) => DialogResult = false;
        var okBtn = Theme.MakeButton($"⬇ 立即下载 ({items.Count})", "primary");
        okBtn.Click += (_, _) =>
        {
            if (isLocal && string.IsNullOrWhiteSpace(dirBox.Text))
            {
                MessageBox.Show(this, "请选择一个本地保存文件夹。", "提示", MessageBoxButton.OK, MessageBoxImage.Information);
                return;
            }
            ChosenFolder = dirBox.Text.Trim();
            CustomFileName = fileNameBox?.Text.Trim() ?? "";
            SaveAsDefault = saveDefaultChk.IsChecked == true;
            FlatDirectory = flatChk.IsChecked == true;
            StartPaused = startNowChk.IsChecked != true;
            Prioritize = priorityChk.IsChecked == true;
            Confirmed = true;
            DialogResult = true;
        };
        foot.Children.Add(cancelBtn);
        foot.Children.Add(okBtn);
        root.Children.Add(foot);
        Content = root;
    }
}

public sealed class DeleteTasksDialog : Window
{
    public bool DeleteLocalFiles { get; private set; }

    public DeleteTasksDialog(Window owner, int count, string nodeLabel)
    {
        Owner = owner;
        Title = "删除下载任务";
        Width = 460;
        Height = 250;
        WindowStartupLocation = WindowStartupLocation.CenterOwner;
        ResizeMode = ResizeMode.NoResize;
        Background = Theme.BgWindow;
        FontFamily = Theme.UiFont;
        Theme.ApplyDarkTitleBar(this);

        var root = new StackPanel { Margin = new Thickness(22) };
        root.Children.Add(Theme.MakeLabel($"确认删除选中的 {count} 个任务？", 16, Theme.TextPrimary, bold: true));
        root.Children.Add(new TextBlock
        {
            Text = $"当前目标节点：{nodeLabel}",
            Foreground = Theme.TextSecondary,
            Margin = new Thickness(0, 6, 0, 14)
        });
        var chk = new CheckBox
        {
            Content = "同时彻底删除磁盘上的已下载文件（不进回收站）",
            Foreground = Theme.Warning,
            IsChecked = false,
            Margin = new Thickness(0, 0, 0, 22)
        };
        root.Children.Add(chk);

        var foot = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right };
        var cancelBtn = Theme.MakeButton("取消");
        cancelBtn.Margin = new Thickness(0, 0, 10, 0);
        cancelBtn.Click += (_, _) => DialogResult = false;
        var delBtn = Theme.MakeButton("确认删除", "danger");
        delBtn.Click += (_, _) =>
        {
            DeleteLocalFiles = chk.IsChecked == true;
            DialogResult = true;
        };
        foot.Children.Add(cancelBtn);
        foot.Children.Add(delBtn);
        root.Children.Add(foot);
        Content = root;
    }
}
