// The demo's made-up mailbox: two Gmail accounts of one person, Alex
// Rivera, and about 30 conversations with made-up people on reserved
// example domains (RFC 2606). store.ts reads it once per page load.

// SeedAccount is a connected account as its settings show it.
export type SeedAccount = {
  key: AccountKey;
  email: string;
  name: string;
  // One of the web app's eight account colours, from 1.
  color: number;
  labels: string[];
};

export type AccountKey = "personal" | "studio";

// SeedFile is a file in files/, as a message carries it.
export type SeedFile = {
  file: string;
  filename: string;
  mediaType: string;
  // Its size in bytes on disk, as the provider would report it.
  size: number;
  // The name an HTML body shows it by, as cid:<cid>; none for a download.
  cid?: string;
};

// remoteImage is the form of an image's address from the web in a seed
// message's HTML, https://<host>.example/<file>, which the fake serves
// from files/ (remote.ts), so it loads only once the visitor shows
// images. Its group is the file's name.
export const remoteImage = /^https:\/\/[a-z0-9.-]+\.example\/([a-z0-9-]+\.(?:jpg|png))$/;

// SeedMessage is one message. from and to are "Name <address>" or "me",
// the account's own address. hoursAgo dates it from the page's load, so
// the list always looks current. html may show images from the web in
// the form of remoteImage, and files by cid:.
export type SeedMessage = {
  from: string;
  to?: string[];
  cc?: string[];
  // The conversation's subject, with "Re: " after the first, unless given.
  subject?: string;
  hoursAgo: number;
  text?: string;
  html?: string;
  files?: SeedFile[];
  unread?: boolean;
  starred?: boolean;
};

// SeedConversation is one conversation: where it is, its labels by full
// name, and its messages, oldest first.
export type SeedConversation = {
  // A fixed id, for a conversation linked from outside the demo; store.ts
  // numbers the others.
  id?: string;
  account: AccountKey;
  subject: string;
  // inbox, archived (All mail only), spam, or trash.
  where?: "inbox" | "archived" | "spam" | "trash";
  labels?: string[];
  messages: SeedMessage[];
};

export const owner = "Alex Rivera";

export const accounts: SeedAccount[] = [
  {
    key: "personal",
    email: "alex@example.com",
    name: "Personal",
    color: 1,
    labels: ["Receipts", "Travel"],
  },
  {
    key: "studio",
    email: "alex.rivera@studio.example",
    name: "Studio",
    color: 2,
    labels: ["Clients", "Clients/Harbor Coffee", "Clients/Tidewater Bikes", "Hiring"],
  },
];

const beachPhoto: SeedFile = {
  file: "beach.jpg",
  filename: "beach.jpg",
  mediaType: "image/jpeg",
  size: 15048,
  cid: "beach",
};
const eTicket: SeedFile = {
  file: "e-ticket.pdf",
  filename: "LK7Q2M e-ticket.pdf",
  mediaType: "application/pdf",
  size: 27791,
};
const invoice: SeedFile = {
  file: "invoice.pdf",
  filename: "Harbor Coffee invoice November.pdf",
  mediaType: "application/pdf",
  size: 24455,
};
const proposal: SeedFile = {
  file: "proposal.pdf",
  filename: "Tidewater Bikes proposal.pdf",
  mediaType: "application/pdf",
  size: 22400,
};
const workSamples: SeedFile = {
  file: "work-samples.pdf",
  filename: "Ines Duarte work samples.pdf",
  mediaType: "application/pdf",
  size: 21131,
};
const drinksPhoto: SeedFile = {
  file: "harbor-drinks.jpg",
  filename: "seasonal-drinks.jpg",
  mediaType: "image/jpeg",
  size: 15627,
};

const dana = "Dana Park <dana@studio.example>";
const sam = "Sam Okafor <sam@studio.example>";
const priya = "Priya Natarajan <priya@harbor.example>";
const maya = "Maya Rivera <maya@example.org>";
const jordan = "Jordan Lee <jordan@example.net>";
const noor = "Noor Haddad <noor@tidewater.example>";

// A plain HTML mail's frame, as a sender's mail tool would write it.
function letter(inner: string): string {
  return `<div style="font-family: Helvetica, Arial, sans-serif; font-size: 15px; line-height: 1.5; color: #1f2933; max-width: 560px">${inner}</div>`;
}

export const conversations: SeedConversation[] = [
  {
    // The landing page opens it in its frame (site/landing/src/scripts/demo.ts).
    id: "c1000000-0000-4000-8000-000000000001",
    account: "studio",
    subject: "Harbor Coffee: homepage drafts",
    labels: ["Clients/Harbor Coffee"],
    messages: [
      {
        from: dana,
        hoursAgo: 24.8,
        text: "Hi Alex,\n\nThe first homepage drafts for Harbor Coffee are in the shared folder. Option B leans on their photography; option C keeps the menu above the fold.\n\nCould you review both before Thursday's call?\n\nDana",
      },
      {
        from: "me",
        to: [dana],
        hoursAgo: 22.3,
        text: "Option C reads better on a phone. Could the hero image crop tighter on B?",
      },
      {
        from: dana,
        hoursAgo: 0.4,
        unread: true,
        text: "Tightened the crop on B and moved the opening hours into the header. Both versions are updated in the folder.\n\nIf C is the pick, I'll prepare the mobile layouts tomorrow.",
      },
    ],
  },
  {
    account: "personal",
    subject: "Sunday dinner",
    messages: [
      {
        from: maya,
        hoursAgo: 1.7,
        unread: true,
        text: "Mum is making rendang on Sunday. Bring the kids around five?\n\nMaya",
      },
    ],
  },
  {
    account: "studio",
    subject: "Interview schedule for the design role",
    labels: ["Hiring"],
    messages: [
      {
        from: sam,
        hoursAgo: 3.2,
        unread: true,
        text: "Three candidates next week: Tuesday 10:00, Wednesday 14:00, Thursday 11:00. Can you join the Wednesday one?\n\nSam",
      },
    ],
  },
  {
    account: "studio",
    subject: "Design crit on Thursday",
    messages: [
      {
        from: sam,
        hoursAgo: 6.5,
        text: "Crit moves to Thursday at 15:00 in the big room. Bring the Harbor Coffee homepage and the Tidewater logo sketches.",
      },
    ],
  },
  {
    account: "personal",
    subject: "Your trip to Yogyakarta is confirmed",
    labels: ["Travel"],
    messages: [
      {
        from: "Lakeside Air <bookings@air.example>",
        hoursAgo: 17.9,
        files: [eTicket],
        html: letter(
          `<p style="font-size: 20px; font-weight: bold; margin: 0 0 12px">Your trip is confirmed</p>
<p>Booking <b>LK7Q2M</b> is confirmed. Your e-ticket is attached.</p>
<table style="border-collapse: collapse; margin: 16px 0">
<tr><td style="padding: 6px 16px 6px 0; color: #616e7c">Flight</td><td style="padding: 6px 0">LK 214</td></tr>
<tr><td style="padding: 6px 16px 6px 0; color: #616e7c">From</td><td style="padding: 6px 0">Jakarta (CGK), 12 December, 07:40</td></tr>
<tr><td style="padding: 6px 16px 6px 0; color: #616e7c">To</td><td style="padding: 6px 0">Yogyakarta (YIA), 12 December, 08:55</td></tr>
<tr><td style="padding: 6px 16px 6px 0; color: #616e7c">Passenger</td><td style="padding: 6px 0">Alex Rivera</td></tr>
</table>
<p style="color: #616e7c; font-size: 13px">Check-in opens 24 hours before departure.</p>`,
        ),
      },
    ],
  },
  {
    account: "studio",
    subject: "Menu photos are ready",
    labels: ["Clients/Harbor Coffee"],
    messages: [
      {
        from: priya,
        hoursAgo: 20.5,
        files: [drinksPhoto],
        html: letter(
          `<p>Hi Alex,</p>
<p>The new menu photos are uploaded. Here is the one we'd like on the homepage, from our photo library:</p>
<p><img src="https://photos.harbor.example/menu-photo.jpg" alt="Harbor Coffee's new menu board" width="480" style="max-width: 100%; height: auto; border-radius: 6px"></p>
<p>The seasonal drinks shot came out especially well too; it's attached.</p>
<p>Priya<br><span style="color: #616e7c">Harbor Coffee</span></p>`,
        ),
      },
    ],
  },
  {
    account: "personal",
    subject: "Hotel booking: Kotagede Guesthouse",
    labels: ["Travel"],
    messages: [
      {
        from: "StayWell <reservations@staywell.example>",
        hoursAgo: 30,
        html: letter(
          `<p style="font-size: 20px; font-weight: bold; margin: 0 0 12px">See you in Yogyakarta</p>
<p>Your room at <b>Kotagede Guesthouse</b> is booked for 12 to 15 December, three nights, two guests.</p>
<p>Check-in from 14:00. Breakfast is served in the garden from 07:00.</p>
<p style="color: #616e7c; font-size: 13px">Reservation SW-88213. Free cancellation until 10 December.</p>`,
        ),
      },
    ],
  },
  {
    account: "personal",
    subject: "Your order has shipped",
    labels: ["Receipts"],
    messages: [
      {
        from: "Corner Books <orders@books.example>",
        hoursAgo: 42.75,
        html: letter(
          `<p>Your order <b>#4821</b> is on its way and should arrive on Friday.</p>
<ul style="padding-left: 20px"><li>The Overstory, paperback</li><li>A Field Guide to Getting Lost, paperback</li></ul>
<p style="color: #616e7c; font-size: 13px">Total paid: 31.50. Thank you for shopping with an independent bookshop.</p>`,
        ),
      },
    ],
  },
  {
    account: "personal",
    subject: "Climbing on Saturday?",
    messages: [
      {
        from: jordan,
        hoursAgo: 47,
        text: "The gym opens a new wall on Saturday. Up for a session in the morning?",
      },
      {
        from: "me",
        to: [jordan],
        hoursAgo: 46,
        text: "Yes! 9:00 at the entrance?",
      },
      {
        from: jordan,
        hoursAgo: 45.5,
        starred: true,
        text: "9:00 it is. I'll bring the spare chalk bag.",
      },
    ],
  },
  {
    account: "personal",
    subject: "Dentist appointment reminder",
    messages: [
      {
        from: "Bright Smile Dental <reminders@dental.example>",
        hoursAgo: 52,
        text: "This is a reminder of your check-up on Tuesday 2 December at 16:30 with Dr. Wijaya. Reply to this message to change the time.",
      },
    ],
  },
  {
    account: "studio",
    subject: "Work samples: Ines Duarte",
    labels: ["Hiring"],
    messages: [
      {
        from: "Ines Duarte <ines.duarte@example.net>",
        to: ["me", sam],
        hoursAgo: 58,
        files: [workSamples],
        text: "Hello Alex and Sam,\n\nThank you for the invitation to interview. As asked, my work samples are attached: three identity projects and one booking app.\n\nLooking forward to Wednesday.\n\nInes Duarte",
      },
    ],
  },
  {
    account: "studio",
    subject: "Office closed on 1 December",
    messages: [
      {
        from: "Studio Ops <ops@studio.example>",
        hoursAgo: 72,
        text: "The office is closed on Monday 1 December for maintenance. Work from home that day.",
      },
    ],
  },
  {
    account: "studio",
    subject: "Harbor Coffee: launch date",
    labels: ["Clients/Harbor Coffee"],
    messages: [
      {
        from: priya,
        hoursAgo: 80,
        text: "Hi Alex, the owners would like the new site live before the holiday menu starts on 15 December. Is that realistic?",
      },
      {
        from: "me",
        to: [priya],
        hoursAgo: 78,
        text: "It is if we pick the homepage this week. I'll send both options after Thursday's crit.",
      },
      {
        from: priya,
        hoursAgo: 76,
        starred: true,
        text: "Perfect. 15 December it is, then. I'll tell the team.",
      },
    ],
  },
  {
    account: "personal",
    subject: "Two books due next week",
    messages: [
      {
        from: "City Library <notices@library.example>",
        hoursAgo: 97.25,
        text: '"The Overstory" and "Braiding Sweetgrass" are due on 2 December. Renew online anytime.',
      },
    ],
  },
  {
    account: "studio",
    subject: "Standup notes, week 47",
    where: "archived",
    messages: [
      {
        from: dana,
        to: ["me", sam],
        hoursAgo: 100,
        text: "Harbor Coffee: homepage options B and C in review.\nTidewater Bikes: logo sketches by Friday.\nHiring: three interviews booked for next week.",
      },
    ],
  },
  {
    account: "personal",
    subject: "Your electricity bill for November",
    labels: ["Receipts"],
    where: "archived",
    messages: [
      {
        from: "Bright Power <billing@power.example>",
        hoursAgo: 110,
        html: letter(
          `<p>Your November bill is ready.</p>
<p style="font-size: 24px; font-weight: bold; margin: 8px 0">412,800</p>
<p>It will be paid from your account on 5 December. You used 9% less than in October.</p>`,
        ),
      },
    ],
  },
  {
    account: "studio",
    subject: "Invoice for November",
    labels: ["Clients"],
    messages: [
      {
        from: priya,
        hoursAgo: 115.8,
        files: [invoice],
        text: "Attached is the approved invoice for November. Payment goes out on the 30th.",
      },
    ],
  },
  {
    account: "personal",
    subject: "Photos from the beach",
    messages: [
      {
        from: maya,
        hoursAgo: 130,
        starred: true,
        files: [beachPhoto],
        html: letter(
          `<p>Found this one from Parangtritis. The kids still talk about the kite.</p>
<p><img src="cid:beach" alt="Sunset over the beach" width="480" style="max-width: 100%; height: auto; border-radius: 6px"></p>
<p>Maya</p>`,
        ),
      },
    ],
  },
  {
    account: "personal",
    subject: "Book club: December pick",
    messages: [
      {
        from: jordan,
        cc: ["Rosa Lim <rosa@example.org>"],
        hoursAgo: 145,
        text: 'Votes are in: December is "Braiding Sweetgrass". We meet on the 18th at Rosa\'s.',
      },
      {
        from: "Rosa Lim <rosa@example.org>",
        to: [jordan, "me"],
        hoursAgo: 144,
        text: "I'll make tea and the pandan cake. Bring a plant cutting to swap if you have one.",
      },
    ],
  },
  {
    account: "studio",
    subject: "Proposal for Tidewater Bikes",
    labels: ["Clients/Tidewater Bikes"],
    messages: [
      {
        from: "me",
        to: [noor],
        hoursAgo: 150,
        files: [proposal],
        text: "Hi Noor,\n\nThe proposal for the new identity and shop pages is attached: three phases over eight weeks. Happy to walk through it on a call.\n\nAlex",
      },
      {
        from: noor,
        hoursAgo: 148,
        text: "Thanks Alex. Phase one looks right. Can we start with the logo before the shop pages?",
      },
    ],
  },
  {
    account: "studio",
    subject: "Brand colours for Tidewater Bikes",
    labels: ["Clients/Tidewater Bikes"],
    where: "archived",
    messages: [
      {
        from: noor,
        hoursAgo: 155,
        text: "We like the deep teal from the first sketch. Could you try it with a warm orange accent?",
      },
    ],
  },
  {
    account: "personal",
    subject: "Five plants that like the shade",
    messages: [
      {
        from: "Weekly Garden <news@garden.example>",
        hoursAgo: 159,
        html: `<div style="font-family: Georgia, serif; color: #23312a; background: #f3f6ef; padding: 24px; max-width: 560px">
<p style="font-size: 12px; letter-spacing: 0.08em; color: #5b7a5e; margin: 0">WEEKLY GARDEN</p>
<h1 style="font-size: 26px; margin: 8px 0 16px">Five plants that like the shade</h1>
<p><img src="https://news.garden.example/shade-garden.jpg" alt="Ferns and hostas in a shady corner" width="512" style="max-width: 100%; height: auto"></p>
<p>That dark corner by the fence can still be green. This week: ferns, hostas, and three more plants that grow without much sun.</p>
<ol style="padding-left: 20px"><li>Maidenhair fern</li><li>Hosta</li><li>Peace lily</li><li>Calathea</li><li>Begonia</li></ol>
<p style="font-size: 12px; color: #5b7a5e">You get this because you signed up at the spring plant fair.</p>
</div>`,
      },
    ],
  },
  {
    account: "personal",
    subject: "Airport pickup on the 12th",
    messages: [
      {
        from: "me",
        to: [maya],
        hoursAgo: 60,
        text: "Our flight lands at 08:55 on the 12th. Could you pick us up, or should we take the train in?",
      },
    ],
  },
  {
    account: "studio",
    subject: "Quarterly tax reminder",
    messages: [
      {
        from: "Rina Halim <rina@ledger.example>",
        hoursAgo: 210,
        text: "A reminder that the studio's quarterly tax filing is due on 15 December. Send me the October and November expense receipts by the 8th.",
      },
    ],
  },
  {
    account: "personal",
    subject: "Sunday route: the lake loop",
    where: "archived",
    messages: [
      {
        from: "Lake Runners <hello@runners.example>",
        hoursAgo: 260,
        text: "This Sunday we run the lake loop, 8 km, starting 06:00 at the north gate. Walkers welcome for the first half.",
      },
    ],
  },
  {
    account: "studio",
    subject: "Offer accepted",
    labels: ["Hiring"],
    where: "archived",
    messages: [
      {
        from: "Lina Ortega <lina@example.org>",
        hoursAgo: 300,
        text: "Hi Alex, I'm happy to accept the junior designer offer. I can start on 5 January.",
      },
    ],
  },
  {
    account: "studio",
    subject: "Coffee tasting at the roastery",
    labels: ["Clients/Harbor Coffee"],
    where: "archived",
    messages: [
      {
        from: priya,
        hoursAgo: 330,
        text: "The team is invited to a tasting at the roastery next Friday at 16:00. Bring anyone who worked on the menu design.",
      },
    ],
  },
  {
    account: "personal",
    subject: "You have won a free cruise",
    where: "spam",
    messages: [
      {
        from: "Prize Desk <winner@prizes.example>",
        hoursAgo: 20,
        unread: true,
        text: "Congratulations! Claim your free cruise today by confirming your card details.",
      },
    ],
  },
  {
    account: "studio",
    subject: "Boost your search ranking in 7 days",
    where: "spam",
    messages: [
      {
        from: "Growth Hacks <offers@seo.example>",
        hoursAgo: 70,
        text: "We guarantee first-page results for studio.example. Reply now for a free audit.",
      },
    ],
  },
  {
    account: "personal",
    subject: "Weekend sale: 40% off rain jackets",
    where: "trash",
    messages: [
      {
        from: "Trailhead Outfitters <deals@trailhead.example>",
        hoursAgo: 90,
        html: letter(
          `<p style="font-size: 22px; font-weight: bold; margin: 0 0 8px">Rain is coming. So is the sale.</p>
<p>40% off every rain jacket this weekend only.</p>`,
        ),
      },
    ],
  },
];
