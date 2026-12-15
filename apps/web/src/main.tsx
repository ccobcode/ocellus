import * as React from "react";
import { createRoot } from "react-dom/client";
import { ConsoleRoot } from "@/app/console-root";
import { definePlaces } from "@/navigation";
import { App } from "@/ocellus/app/app";
import { contributeOcellusPalette } from "@/ocellus/app/palette";
import { placeOf } from "@/ocellus/app/places";
import { ocellusEn } from "@/ocellus/messages/en";
import { ocellusZhCN } from "@/ocellus/messages/zh-CN";
import "@/app/globals.css";

definePlaces(placeOf);
contributeOcellusPalette();

createRoot(document.getElementById("root") as HTMLElement).render(
    <React.StrictMode>
        <ConsoleRoot messages={{ en: ocellusEn, "zh-CN": ocellusZhCN }}>
            <App />
        </ConsoleRoot>
    </React.StrictMode>,
);
