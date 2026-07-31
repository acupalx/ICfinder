document.addEventListener("DOMContentLoaded", function () {
  const openBtn = document.getElementById("open-compare-btn");
  const panel = document.getElementById("compare-panel");
  const closeBtn = document.getElementById("compare-panel-close");
  const modeButtons = panel ? panel.querySelectorAll(".compare-mode-btn") : [];
  const customShopsRow = document.getElementById("custom-shops-row");
  const customShopsInput = document.getElementById("custom-shops-count");
  const shippingInput = document.getElementById("shipping-cost");
  const runBtn = document.getElementById("compare-run-btn");
  const resultBox = document.getElementById("compare-result");
  const applyBtn = document.getElementById("compare-apply-btn");

  if (!openBtn || !panel) return;

  let lastPlan = null;
  let selectedMode = "smart";

  openBtn.addEventListener("click", () => panel.classList.toggle("open"));
  closeBtn && closeBtn.addEventListener("click", () => panel.classList.remove("open"));

  modeButtons.forEach((btn) => {
    btn.addEventListener("click", () => {
      modeButtons.forEach((b) => b.classList.remove("active"));
      btn.classList.add("active");
      selectedMode = btn.dataset.mode;
      customShopsRow.style.display = selectedMode === "custom" ? "flex" : "none";
      resultBox.innerHTML = "";
      applyBtn.style.display = "none";
      lastPlan = null;
    });
  });

  function getShippingCost() {
    return parseFloat(shippingInput.value) || 100;
  }

  function getCheckedShops() {
    if (window.cartHelpers && window.cartHelpers.getSelectedShops) {
      return window.cartHelpers.getSelectedShops();
    }
    const checked = [];
    document.querySelectorAll("#shops-filter input[type=checkbox]:checked")
      .forEach((cb) => checked.push(cb.value));
    return checked;
  }

  async function fetchAllVariants(cartItems) {
    return Promise.all(
      cartItems.map(async (item) => {
        try {
          const res = await fetch(`/api/variants/${encodeURIComponent(item.name)}`);
          if (!res.ok) throw new Error("fetch failed");
          const data = await res.json();
          return { cartItem: item, variants: data.variants || [] };
        } catch {
          return { cartItem: item, variants: [] };
        }
      })
    );
  }

  function filterToShops(variants, allowedShops) {
    if (!allowedShops || allowedShops.length === 0) return variants;
    return variants.filter((v) =>
      allowedShops.some((s) => s.toLowerCase() === (v.shopName || "").toLowerCase())
    );
  }

  // Per-item cheapest, ignoring shipping
  function planLowest(itemsWithVariants, checkedShops) {
    const assignments = [];
    let total = 0;
    for (const { cartItem, variants } of itemsWithVariants) {
      const available = filterToShops(variants, checkedShops).filter(v => v.inStock && v.newprice != null);
      if (available.length === 0) {
        assignments.push({
          cartItemId: cartItem.id, variantId: cartItem.variantId,
          shopName: null, price: parseFloat(cartItem.newprice ?? cartItem.priceMin) || 0,
          img: cartItem.img, shopicon: cartItem.shopicon,
          name: cartItem.name, qty: cartItem.qty, fallback: true,
        });
        total += (parseFloat(cartItem.newprice ?? cartItem.priceMin) || 0) * (cartItem.qty || 1);
        continue;
      }
      const best = available.reduce((a, b) => b.newprice < a.newprice ? b : a);
      assignments.push({
        cartItemId: cartItem.id, variantId: best.id,
        shopName: best.shopName, price: best.newprice,
        img: best.img, shopicon: best.shopicon,
        name: cartItem.name, qty: cartItem.qty, fallback: false,
      });
      total += best.newprice * (cartItem.qty || 1);
    }
    const shops = new Set(assignments.filter(a => a.shopName).map(a => a.shopName));
    return { assignments, total, shopCount: shops.size };
  }

  // Exactly N shops, minimize total product cost (no shipping in optimization)
  function planNShops(itemsWithVariants, checkedShops, n) {
    const perProduct = itemsWithVariants.map(({ cartItem, variants }) => ({
      cartItem,
      variants: filterToShops(variants, checkedShops).filter(v => v.inStock && v.newprice != null),
    }));
    const shopSet = new Set();
    perProduct.forEach(({ variants }) => variants.forEach((v) => shopSet.add(v.shopName)));
    const allShops = [...shopSet];
    if (allShops.length < n) {
      return { error: `Недостатньо магазинів. Доступно лише ${allShops.length}, потрібно ${n}.` };
    }
    const combos = combinations(allShops, n);
    let bestTotal = Infinity;
    let bestAssignments = null;
    for (const combo of combos) {
      const comboSet = new Set(combo);
      let total = 0;
      const assignments = [];
      let feasible = true;
      for (const { cartItem, variants } of perProduct) {
        const available = variants.filter((v) => comboSet.has(v.shopName));
        if (available.length === 0) { feasible = false; break; }
        const best = available.reduce((a, b) => b.newprice < a.newprice ? b : a);
        total += best.newprice * (cartItem.qty || 1);
        assignments.push({
          cartItemId: cartItem.id, variantId: best.id,
          shopName: best.shopName, price: best.newprice,
          img: best.img, shopicon: best.shopicon,
          name: cartItem.name, qty: cartItem.qty, fallback: false,
        });
      }
      if (feasible && total < bestTotal) {
        bestTotal = total;
        bestAssignments = assignments;
      }
    }
    if (!bestAssignments) {
      return { error: `Неможливо знайти комбінацію з ${n} магазин(ів), що покривають усі товари.` };
    }
    return { assignments: bestAssignments, total: bestTotal, shopCount: n };
  }

  // Smart mode: try all possible shop counts (1..maxShops), pick the one
  // with lowest total INCLUDING shipping. shipping = (shopCount - 1) * shippingCost
  // (first shop is "free" — you'd pay shipping anyway for at least one)
  function planSmart(itemsWithVariants, checkedShops, shippingCost) {
    const perProduct = itemsWithVariants.map(({ cartItem, variants }) => ({
      cartItem,
      variants: filterToShops(variants, checkedShops).filter(v => v.inStock && v.newprice != null),
    }));
    const shopSet = new Set();
    perProduct.forEach(({ variants }) => variants.forEach((v) => shopSet.add(v.shopName)));
    const allShops = [...shopSet];

    if (allShops.length === 0) {
      return { error: "Жоден магазин не має товарів зі списку." };
    }

    let bestPlan = null;
    const maxShops = Math.min(allShops.length, 8); // cap for performance

    for (let n = 1; n <= maxShops; n++) {
      const combos = combinations(allShops, n);
      for (const combo of combos) {
        const comboSet = new Set(combo);
        let productTotal = 0;
        const assignments = [];
        let feasible = true;

        for (const { cartItem, variants } of perProduct) {
          const available = variants.filter((v) => comboSet.has(v.shopName));
          if (available.length === 0) { feasible = false; break; }
          const best = available.reduce((a, b) => b.newprice < a.newprice ? b : a);
          productTotal += best.newprice * (cartItem.qty || 1);
          assignments.push({
            cartItemId: cartItem.id, variantId: best.id,
            shopName: best.shopName, price: best.newprice,
            img: best.img, shopicon: best.shopicon,
            name: cartItem.name, qty: cartItem.qty, fallback: false,
          });
        }

        if (!feasible) continue;

        const usedShops = new Set(assignments.map(a => a.shopName));
        const shippingTotal = (usedShops.size - 1) * shippingCost;
        const grandTotal = productTotal + shippingTotal;

        if (!bestPlan || grandTotal < bestPlan.grandTotal) {
          bestPlan = {
            assignments,
            productTotal,
            shippingTotal,
            grandTotal,
            shopCount: usedShops.size,
          };
        }
      }
    }

    if (!bestPlan) {
      return { error: "Неможливо знайти комбінацію магазинів, що покривають усі товари." };
    }

    return bestPlan;
  }

  function combinations(arr, k) {
    if (k === 0) return [[]];
    if (arr.length < k) return [];
    const [first, ...rest] = arr;
    return [...combinations(rest, k - 1).map((c) => [first, ...c]), ...combinations(rest, k)];
  }

  // ── Render ──
  function renderResult(plan, shippingCost) {
    if (plan.error) {
      resultBox.innerHTML = `<p class="compare-error">${plan.error}</p>`;
      applyBtn.style.display = "none";
      lastPlan = null;
      return;
    }

    const byShop = {};
    plan.assignments.forEach((a) => {
      const key = a.shopName || "Без магазину";
      if (!byShop[key]) byShop[key] = { items: [], shopicon: a.shopicon };
      byShop[key].items.push(a);
    });

    const shopEntries = Object.entries(byShop);
    const productTotal = plan.productTotal ?? plan.total;
    const usedShopCount = plan.shopCount ?? shopEntries.length;
    const shippingTotal = plan.shippingTotal ?? (usedShopCount - 1) * shippingCost;
    const grandTotal = productTotal + shippingTotal;

    let html = `<div class="compare-result-shops">`;
    shopEntries.forEach(([shop, data]) => {
      const shopTotal = data.items.reduce((s, i) => s + i.price * (i.qty || 1), 0);
      html += `
        <div class="compare-shop-group">
          <div class="compare-shop-header">
            ${data.shopicon
              ? `<img src="${data.shopicon}" class="compare-shop-icon" alt="${shop}" onerror="this.style.display='none'" />`
              : `<span>🏪</span>`}
            <strong>${shop}</strong>
            <span class="compare-shop-subtotal">${shopTotal.toFixed(2)} ₴</span>
          </div>
          <ul class="compare-shop-items">
            ${data.items.map((i) =>
              `<li>
                <span class="compare-item-name">${i.name}</span>
                <span class="compare-item-price">${i.price.toFixed(2)} ₴ × ${i.qty}${i.fallback ? " ⚠️" : ""}</span>
              </li>`
            ).join("")}
          </ul>
        </div>`;
    });
    html += `</div>`;

    html += `
      <div class="compare-grand-total">
        <span>Товари:</span>
        <strong>${productTotal.toFixed(2)} ₴</strong>
      </div>`;

    if (usedShopCount > 1) {
      html += `
        <div class="compare-breakdown">
          Доставка: ${usedShopCount} магазин(ів) × ${shippingCost} ₴ = ${shippingTotal.toFixed(2)} ₴
          (перший магазин безкоштовно, +${shippingCost} ₴ за кожен додатковий)
        </div>`;
    }

    html += `
      <div class="compare-grand-total" style="font-size:18px; border-top: 3px solid #2d6a4f;">
        <span>Разом з доставкою:</span>
        <strong>${grandTotal.toFixed(2)} ₴</strong>
      </div>`;

    resultBox.innerHTML = html;
    applyBtn.style.display = "block";
    lastPlan = plan;
  }

  // ── Run ──
  runBtn && runBtn.addEventListener("click", async () => {
    const cart = JSON.parse(localStorage.getItem("cart")) || [];
    if (cart.length === 0) {
      resultBox.innerHTML = `<p class="compare-error">Список порожній.</p>`;
      return;
    }

    const checkedShops = getCheckedShops();
    const shippingCost = getShippingCost();

    resultBox.innerHTML = `<p class="compare-loading">Завантаження варіантів...</p>`;
    applyBtn.style.display = "none";
    lastPlan = null;

    const itemsWithVariants = await fetchAllVariants(cart);
    let plan;

    if (selectedMode === "smart") {
      plan = planSmart(itemsWithVariants, checkedShops, shippingCost);
    } else if (selectedMode === "lowest") {
      plan = planLowest(itemsWithVariants, checkedShops);
      plan.productTotal = plan.total;
    } else if (selectedMode === "1") {
      plan = planNShops(itemsWithVariants, checkedShops, 1);
      if (!plan.error) plan.productTotal = plan.total;
    } else if (selectedMode === "custom") {
      const n = parseInt(customShopsInput.value);
      if (!n || n < 1) {
        resultBox.innerHTML = `<p class="compare-error">Введіть кількість магазинів (≥ 1).</p>`;
        return;
      }
      plan = planNShops(itemsWithVariants, checkedShops, n);
      if (!plan.error) plan.productTotal = plan.total;
    }

    renderResult(plan, shippingCost);
  });

  // ── Apply ──
  applyBtn && applyBtn.addEventListener("click", () => {
    if (!lastPlan) return;
    let cart = JSON.parse(localStorage.getItem("cart")) || [];
    lastPlan.assignments.forEach((a) => {
      const item = cart.find((i) => i.id === a.cartItemId);
      if (item && a.variantId != null) {
        item.variantId = a.variantId;
        item.img = a.img;
        item.shopicon = a.shopicon;
        item.newprice = a.price;
        item.oldprice = null;
      }
    });
    localStorage.setItem("cart", JSON.stringify(cart));
    if (window.cartHelpers && window.cartHelpers.renderCart) {
      window.cartHelpers.renderCart();
    }
    applyBtn.textContent = "✓ Застосовано!";
    applyBtn.disabled = true;
    setTimeout(() => { applyBtn.textContent = "Застосувати до списку"; applyBtn.disabled = false; }, 2000);
  });
});
