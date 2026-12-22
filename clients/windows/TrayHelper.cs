using System.Drawing;
using System.Windows.Forms;

namespace Teldeck.Desktop;

public sealed class TrayHelper : IDisposable
{
    private readonly NotifyIcon _icon;

    public TrayHelper(Action onOpen, Action onExit)
    {
        var menu = new ContextMenuStrip();
        menu.Items.Add("打开 Teldeck 主窗口", null, (_, _) => onOpen());
        menu.Items.Add(new ToolStripSeparator());
        menu.Items.Add("彻底退出 Teldeck", null, (_, _) => onExit());

        _icon = new NotifyIcon
        {
            Text = "Teldeck 高速媒体下载器",
            Icon = SystemIcons.Application,
            ContextMenuStrip = menu,
            Visible = true
        };
        _icon.DoubleClick += (_, _) => onOpen();
    }

    public void ShowBalloon(string title, string message)
    {
        try
        {
            _icon.ShowBalloonTip(2500, title, message, ToolTipIcon.Info);
        }
        catch { }
    }

    public void Dispose()
    {
        _icon.Visible = false;
        _icon.Dispose();
    }
}
