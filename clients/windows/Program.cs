using System.Windows;

namespace Teldeck.Desktop;

public static class Program
{
    [STAThread]
    public static void Main()
    {
        var app = new Application { ShutdownMode = ShutdownMode.OnMainWindowClose };
        var settings = DesktopSettings.Load();
        using var localEngine = new LocalEngineHost();

        app.DispatcherUnhandledException += (_, e) =>
        {
            MessageBox.Show(e.Exception.Message, "Teldeck 运行异常", MessageBoxButton.OK, MessageBoxImage.Error);
            e.Handled = true;
        };

        try
        {
            localEngine.StartOrRestartAsync(settings).GetAwaiter().GetResult();
        }
        catch (Exception ex)
        {
            MessageBox.Show(
                $"本地下载内核启动警告：{ex.Message}\n\n您仍可正常打开界面并关联/操作远程飞牛 NAS 节点。",
                "Teldeck 启动提示",
                MessageBoxButton.OK,
                MessageBoxImage.Warning);
        }

        var win = new MainWindow(settings, localEngine);
        app.Run(win);
    }
}
