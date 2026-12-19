package com.github.catvod.spider;

import android.app.Application;
import android.content.Context;

/** Fallback for plugins that expect the host to supply Init. */
public final class Init {
    private static volatile Application app;
    public static void init(Context context) { app = (Application) context.getApplicationContext(); }
    public static Application context() { return app; }
    public static Application get() { return app; }
}
