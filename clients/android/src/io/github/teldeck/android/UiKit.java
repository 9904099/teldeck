package io.github.teldeck.android;

import android.content.Context;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.text.InputType;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;

public final class UiKit {
    public static final int BG_WINDOW   = Color.parseColor("#0C1219");
    public static final int BG_BAR      = Color.parseColor("#121B24");
    public static final int BG_CARD     = Color.parseColor("#16212D");
    public static final int BG_ELEVATED = Color.parseColor("#1E2C3C");
    public static final int BG_INPUT    = Color.parseColor("#0E161F");
    public static final int BORDER      = Color.parseColor("#253649");

    public static final int TEXT_PRI    = Color.parseColor("#EAF2FA");
    public static final int TEXT_SEC    = Color.parseColor("#9AB0C6");
    public static final int TEXT_MUTED  = Color.parseColor("#657D95");

    public static final int ACCENT      = Color.parseColor("#3B9EFF");
    public static final int ACCENT_SOFT = Color.parseColor("#183452");
    public static final int SUCCESS     = Color.parseColor("#22C55E");
    public static final int SUCCESS_SOFT= Color.parseColor("#133826");
    public static final int WARNING     = Color.parseColor("#F59E0B");
    public static final int DANGER      = Color.parseColor("#EF4444");
    public static final int DANGER_SOFT = Color.parseColor("#3F1A1E");

    private UiKit() {}

    public static int dp(Context ctx, float v) {
        return Math.round(TypedValue.applyDimension(
            TypedValue.COMPLEX_UNIT_DIP, v, ctx.getResources().getDisplayMetrics()));
    }

    public static GradientDrawable roundRect(int fill, int stroke, int radiusDp, Context ctx) {
        GradientDrawable gd = new GradientDrawable();
        gd.setColor(fill);
        gd.setCornerRadius(dp(ctx, radiusDp));
        if (stroke != 0) gd.setStroke(dp(ctx, 1), stroke);
        return gd;
    }

    public static LinearLayout card(Context ctx) {
        LinearLayout box = new LinearLayout(ctx);
        box.setOrientation(LinearLayout.VERTICAL);
        box.setBackground(roundRect(BG_CARD, BORDER, 12, ctx));
        int p = dp(ctx, 14);
        box.setPadding(p, p, p, p);
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        lp.bottomMargin = dp(ctx, 10);
        box.setLayoutParams(lp);
        return box;
    }

    public static TextView label(Context ctx, String text, float sp, int color, boolean bold) {
        TextView tv = new TextView(ctx);
        tv.setText(text);
        tv.setTextSize(TypedValue.COMPLEX_UNIT_SP, sp);
        tv.setTextColor(color);
        if (bold) tv.setTypeface(Typeface.DEFAULT_BOLD);
        return tv;
    }

    public static TextView pill(Context ctx, String text, int bg, int fg) {
        TextView tv = label(ctx, text, 11.5f, fg, true);
        tv.setBackground(roundRect(bg, 0, 10, ctx));
        tv.setPadding(dp(ctx, 8), dp(ctx, 3), dp(ctx, 8), dp(ctx, 3));
        return tv;
    }

    public static Button button(Context ctx, String text, String style) {
        Button b = new Button(ctx);
        b.setAllCaps(false);
        b.setText(text);
        b.setTextSize(TypedValue.COMPLEX_UNIT_SP, 13f);
        b.setMinHeight(dp(ctx, 36));
        b.setMinimumHeight(dp(ctx, 36));
        b.setPadding(dp(ctx, 12), dp(ctx, 6), dp(ctx, 12), dp(ctx, 6));

        int bg = BG_ELEVATED;
        int fg = TEXT_PRI;
        int border = BORDER;
        if ("primary".equals(style)) {
            bg = ACCENT; fg = Color.WHITE; border = ACCENT;
        } else if ("danger".equals(style)) {
            bg = DANGER_SOFT; fg = Color.parseColor("#FCA5A5"); border = Color.parseColor("#7F1D1D");
        } else if ("active".equals(style)) {
            bg = ACCENT_SOFT; fg = ACCENT; border = ACCENT;
        } else if ("remote".equals(style)) {
            bg = SUCCESS_SOFT; fg = SUCCESS; border = SUCCESS;
        }
        b.setTextColor(fg);
        b.setBackground(roundRect(bg, border, 8, ctx));
        return b;
    }

    public static EditText input(Context ctx, String hint, boolean password) {
        EditText et = new EditText(ctx);
        et.setHint(hint);
        et.setHintTextColor(TEXT_MUTED);
        et.setTextColor(TEXT_PRI);
        et.setTextSize(TypedValue.COMPLEX_UNIT_SP, 13.5f);
        et.setSingleLine(true);
        if (password) {
            et.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD);
        }
        et.setBackground(roundRect(BG_INPUT, BORDER, 8, ctx));
        int px = dp(ctx, 11);
        int py = dp(ctx, 9);
        et.setPadding(px, py, px, py);
        return et;
    }

    public static View hSpacer(Context ctx, int widthDp) {
        View v = new View(ctx);
        v.setLayoutParams(new LinearLayout.LayoutParams(dp(ctx, widthDp), 1));
        return v;
    }

    public static LinearLayout row(Context ctx) {
        LinearLayout r = new LinearLayout(ctx);
        r.setOrientation(LinearLayout.HORIZONTAL);
        r.setGravity(Gravity.CENTER_VERTICAL);
        return r;
    }
}
