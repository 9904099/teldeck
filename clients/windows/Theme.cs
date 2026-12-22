using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Interop;
using System.Windows.Media;

namespace Teldeck.Desktop;

public static class Theme
{
    public static readonly Brush BgWindow = BrushOf("#0C1219");
    public static readonly Brush BgBar = BrushOf("#121B24");
    public static readonly Brush BgSidebar = BrushOf("#101821");
    public static readonly Brush BgCard = BrushOf("#16212D");
    public static readonly Brush BgElevated = BrushOf("#1D2B3A");
    public static readonly Brush BgInput = BrushOf("#0F1720");
    public static readonly Brush BorderSubtle = BrushOf("#243446");
    public static readonly Brush BorderStrong = BrushOf("#334B65");

    public static readonly Brush TextPrimary = BrushOf("#EAF2FA");
    public static readonly Brush TextSecondary = BrushOf("#9AB0C6");
    public static readonly Brush TextMuted = BrushOf("#677E95");

    public static readonly Brush Accent = BrushOf("#3B9EFF");
    public static readonly Brush AccentHover = BrushOf("#5EB0FF");
    public static readonly Brush AccentSoft = BrushOf("#1A3552");
    public static readonly Brush Success = BrushOf("#22C55E");
    public static readonly Brush SuccessSoft = BrushOf("#133826");
    public static readonly Brush Warning = BrushOf("#F59E0B");
    public static readonly Brush WarningSoft = BrushOf("#3D2B10");
    public static readonly Brush Danger = BrushOf("#EF4444");
    public static readonly Brush DangerSoft = BrushOf("#3F1A1E");

    public static readonly FontFamily UiFont = new("Microsoft YaHei UI, Segoe UI");

    public static SolidColorBrush BrushOf(string hex)
    {
        var color = (Color)ColorConverter.ConvertFromString(hex);
        var b = new SolidColorBrush(color);
        b.Freeze();
        return b;
    }

    public static void ApplyDarkTitleBar(Window window)
    {
        window.SourceInitialized += (_, _) =>
        {
            try
            {
                var hwnd = new WindowInteropHelper(window).Handle;
                int dark = 1;
                DwmSetWindowAttribute(hwnd, 20, ref dark, sizeof(int));
            }
            catch { }
        };
    }

    [DllImport("dwmapi.dll")]
    private static extern int DwmSetWindowAttribute(IntPtr hwnd, int attr, ref int attrValue, int attrSize);

    public static Button MakeButton(string text, string kind = "secondary", Thickness? padding = null)
    {
        var bg = kind switch
        {
            "primary" => Accent,
            "danger" => DangerSoft,
            "ghost" => Brushes.Transparent,
            "active-pill" => AccentSoft,
            _ => BgElevated
        };
        var fg = kind switch
        {
            "primary" => Brushes.White,
            "danger" => BrushOf("#FCA5A5"),
            "active-pill" => AccentHover,
            _ => TextPrimary
        };
        var border = kind switch
        {
            "primary" => Accent,
            "danger" => BrushOf("#7F1D1D"),
            "active-pill" => Accent,
            "ghost" => Brushes.Transparent,
            _ => BorderSubtle
        };

        var btn = new Button
        {
            Content = text,
            Background = bg,
            Foreground = fg,
            BorderBrush = border,
            BorderThickness = new Thickness(1),
            Padding = padding ?? new Thickness(12, 6, 12, 6),
            FontFamily = UiFont,
            FontSize = 13,
            Cursor = System.Windows.Input.Cursors.Hand
        };

        var template = new ControlTemplate(typeof(Button));
        var bd = new FrameworkElementFactory(typeof(Border));
        bd.Name = "Bd";
        bd.SetValue(Border.CornerRadiusProperty, new CornerRadius(6));
        bd.SetBinding(Border.BackgroundProperty, new System.Windows.Data.Binding("Background") { RelativeSource = System.Windows.Data.RelativeSource.TemplatedParent });
        bd.SetBinding(Border.BorderBrushProperty, new System.Windows.Data.Binding("BorderBrush") { RelativeSource = System.Windows.Data.RelativeSource.TemplatedParent });
        bd.SetBinding(Border.BorderThicknessProperty, new System.Windows.Data.Binding("BorderThickness") { RelativeSource = System.Windows.Data.RelativeSource.TemplatedParent });
        bd.SetBinding(Border.PaddingProperty, new System.Windows.Data.Binding("Padding") { RelativeSource = System.Windows.Data.RelativeSource.TemplatedParent });

        var cp = new FrameworkElementFactory(typeof(ContentPresenter));
        cp.SetValue(FrameworkElement.HorizontalAlignmentProperty, HorizontalAlignment.Center);
        cp.SetValue(FrameworkElement.VerticalAlignmentProperty, VerticalAlignment.Center);
        bd.AppendChild(cp);
        template.VisualTree = bd;

        var hoverTrigger = new Trigger { Property = UIElement.IsMouseOverProperty, Value = true };
        hoverTrigger.Setters.Add(new Setter(UIElement.OpacityProperty, 0.88));
        var disabledTrigger = new Trigger { Property = UIElement.IsEnabledProperty, Value = false };
        disabledTrigger.Setters.Add(new Setter(UIElement.OpacityProperty, 0.42));
        template.Triggers.Add(hoverTrigger);
        template.Triggers.Add(disabledTrigger);

        btn.Template = template;
        return btn;
    }

    public static TextBox MakeTextBox(string placeholder = "", double width = double.NaN)
    {
        var tb = new TextBox
        {
            Background = BgInput,
            Foreground = TextPrimary,
            CaretBrush = Accent,
            BorderBrush = BorderSubtle,
            BorderThickness = new Thickness(1),
            Padding = new Thickness(10, 6, 10, 6),
            FontFamily = UiFont,
            FontSize = 13,
            VerticalContentAlignment = VerticalAlignment.Center,
            ToolTip = string.IsNullOrEmpty(placeholder) ? null : placeholder
        };
        if (!double.IsNaN(width)) tb.Width = width;
        return tb;
    }

    public static PasswordBox MakePasswordBox(double width = double.NaN)
    {
        var pb = new PasswordBox
        {
            Background = BgInput,
            Foreground = TextPrimary,
            CaretBrush = Accent,
            BorderBrush = BorderSubtle,
            BorderThickness = new Thickness(1),
            Padding = new Thickness(10, 6, 10, 6),
            FontFamily = UiFont,
            FontSize = 13,
            VerticalContentAlignment = VerticalAlignment.Center
        };
        if (!double.IsNaN(width)) pb.Width = width;
        return pb;
    }

    public static Border MakeCard(UIElement child, Thickness? padding = null, Thickness? margin = null)
    {
        return new Border
        {
            Background = BgCard,
            BorderBrush = BorderSubtle,
            BorderThickness = new Thickness(1),
            CornerRadius = new CornerRadius(10),
            Padding = padding ?? new Thickness(16),
            Margin = margin ?? new Thickness(0, 0, 0, 12),
            Child = child
        };
    }

    public static Border MakePill(string text, Brush bg, Brush fg)
    {
        return new Border
        {
            Background = bg,
            CornerRadius = new CornerRadius(10),
            Padding = new Thickness(9, 3, 9, 3),
            VerticalAlignment = VerticalAlignment.Center,
            Child = new TextBlock
            {
                Text = text,
                Foreground = fg,
                FontFamily = UiFont,
                FontSize = 12,
                FontWeight = FontWeights.SemiBold
            }
        };
    }

    public static TextBlock MakeLabel(string text, double size = 13, Brush? fg = null, bool bold = false)
    {
        return new TextBlock
        {
            Text = text,
            FontFamily = UiFont,
            FontSize = size,
            Foreground = fg ?? TextPrimary,
            FontWeight = bold ? FontWeights.SemiBold : FontWeights.Normal,
            VerticalAlignment = VerticalAlignment.Center
        };
    }

    public static StackPanel LabeledField(string caption, FrameworkElement input, Thickness? margin = null)
    {
        var sp = new StackPanel { Margin = margin ?? new Thickness(0, 0, 10, 8) };
        sp.Children.Add(new TextBlock
        {
            Text = caption,
            FontFamily = UiFont,
            FontSize = 11.5,
            Foreground = TextSecondary,
            Margin = new Thickness(1, 0, 0, 4)
        });
        input.Margin = new Thickness(0);
        sp.Children.Add(input);
        return sp;
    }
}
