import * as React from "react";
import { createRoot } from "react-dom/client";
import { ConsoleRoot } from "@/app/console-root";
import { App } from "@/ocellus/app/app";
import { contributeOcellusPalette } from "@/ocellus/app/palette";
import { ocellusEn } from "@/ocellus/messages/en";
import { ocellusZhCN } from "@/ocellus/messages/zh-CN";
import "@/app/globals.css";

contributeOcellusPalette();

createRoot(document.getElementById("root") as HTMLElement).render(
    <React.StrictMode>
        <ConsoleRoot messages={{ en: ocellusEn, "zh-CN": ocellusZhCN }}>
            <App />
        </ConsoleRoot>
    </React.StrictMode>,
);
