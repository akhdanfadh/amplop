import menuPhoto from "../images/menu-photo.jpg?url";
import { byId, resettle } from "./dom.ts";
import { holdPanel, naturalHeight } from "./panel.ts";

// Safe to open: Show images, in the app's words (showImages, and
// imagesHidden and imagesShown for the notice before and after); its
// button goes away.
// The panel keeps the height it has with images hidden, and the message
// takes the height of its notice.
const button = byId<HTMLButtonElement>("show-images");
const notice = byId("images-notice");
const panel = notice.closest<HTMLElement>(".viz");
if (panel) holdPanel(panel, () => naturalHeight(panel), () => button.isConnected);
button.addEventListener("click", () => {
  const picture = byId("picture");
  resettle(notice, () => {
    byId("images-text").textContent = "Showing images from the web for this message.";
    button.remove();
  });
  // Asked for only now, as a blocked image is: a made-up photo, a copy
  // of the one the demo's message shows.
  const photo = new Image(960, 640);
  photo.alt = "Harbor Coffee's new menu board";
  photo.addEventListener("load", () => picture.classList.add("loaded"));
  photo.src = menuPhoto;
  picture.replaceChildren(photo);
  picture.classList.add("shown");
  notice.tabIndex = -1;
  notice.focus();
});
